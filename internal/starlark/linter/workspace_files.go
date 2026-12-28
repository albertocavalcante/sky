package linter

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// workspaceFiles are the files that the rules may read for one linted file.
type workspaceFiles struct {
	// open returns the root, or nil to disable disk reads. It is called for the
	// first file, because most linted files need none.
	open func() *os.Root
	// dirs are the directories that state has seen. A lookup from the root opens
	// each directory on the way, and most files share theirs. If one is replaced
	// meanwhile, the next lint sees the new one.
	dirs map[string]*os.Root

	deviceKnown bool
	device      uint64 // that of the root, or 0 if the changes there leave no trace
}

// maxOpenDirs keeps a large workspace from using up the open files of the process.
const maxOpenDirs = 32

// read opens only regular files below the root, limits source size and prevents
// symlinks from escaping the root. The state is that of the file that it opened.
func (w *workspaceFiles) read(name string) ([]byte, FileState, error) {
	name = filepath.FromSlash(name)
	if !filepath.IsLocal(name) || name == "." {
		return nil, FileState{}, os.ErrPermission
	}
	root := w.open()
	if root == nil {
		return nil, FileState{}, os.ErrPermission
	}
	now := time.Now()
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fileStateOf(nil, err, now), err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, FileState{}, err
	}
	if !st.Mode().IsRegular() {
		return nil, FileState{}, fmt.Errorf("%s is not a regular file", name)
	}
	const maxDependencyBytes = 8 << 20
	if st.Size() > maxDependencyBytes {
		return nil, FileState{}, fmt.Errorf("%s exceeds dependency size limit", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxDependencyBytes+1))
	if err != nil {
		return nil, FileState{}, err
	}
	if len(data) > maxDependencyBytes {
		return nil, FileState{}, fmt.Errorf("%s exceeds dependency size limit", name)
	}
	return source.WithoutBOM(data), fileStateOf(st, nil, now), nil
}

// state looks at a file as read would, but does not open it.
func (w *workspaceFiles) state(name string) FileState {
	name = filepath.FromSlash(name)
	// A ".." after a symlink does not lead where the text of the path suggests.
	if !filepath.IsLocal(name) || name == "." || filepath.Clean(name) != name {
		return FileState{}
	}
	root := w.open()
	if root == nil {
		return FileState{}
	}
	if !w.deviceKnown {
		w.device, w.deviceKnown = traceableDevice(root), true
	}
	if w.device == 0 {
		return FileState{}
	}
	now := time.Now()
	if dir := w.dir(root, filepath.Dir(name)); dir != nil {
		root, name = dir, filepath.Base(name)
	}
	// Lstat, because the target of a symlink can lie outside of the workspace.
	info, err := root.Lstat(name)
	state := fileStateOf(info, err, now)
	if state.kind == stateRegular && state.dev != w.device {
		return FileState{} // another file system is mounted there
	}
	return state
}

// dir returns nil if the file must be looked up from the root.
func (w *workspaceFiles) dir(root *os.Root, name string) *os.Root {
	if dir, ok := w.dirs[name]; ok {
		return dir
	}
	if name == "." || len(w.dirs) >= maxOpenDirs {
		return nil
	}
	// The "." makes sure that name is a directory. OpenRoot waits for a named pipe.
	dir, err := root.OpenRoot(name + string(filepath.Separator) + ".")
	if err != nil {
		return nil
	}
	if w.dirs == nil {
		w.dirs = make(map[string]*os.Root)
	}
	w.dirs[name] = dir
	return dir
}

func (w *workspaceFiles) close() {
	for _, dir := range w.dirs {
		_ = dir.Close()
	}
	w.dirs = nil
}

// traceableDevice returns the device of root if its file system is known to keep
// the time of the last change of each file, or else 0. Network file systems can
// answer with an old time.
func traceableDevice(root *os.Root) uint64 {
	f, err := root.Open(".")
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !keepsChangeTime(f) {
		return 0
	}
	dev, _, _, _ := changeOf(info)
	return dev
}
