package linter

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// workspaceLocator caches exact directory lookups for one lint operation. Files
// share most of their parent directories, so each directory is read once.
type workspaceLocator struct {
	places map[string]place
	// Without a limit: the workspace above a directory, and whether a directory
	// in it is a package.
	roots    map[string]string
	packages map[string]bool
}

// place says where the files of one directory belong. The root is empty if they
// are in no workspace.
type place struct{ root, pkgDir string }

func newWorkspaceLocator() *workspaceLocator {
	return &workspaceLocator{places: make(map[string]place), roots: make(map[string]string), packages: make(map[string]bool)}
}

// withinRoot uses path components, not a string prefix, for the boundary.
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func hasRegularMarker(dir string, names ...string) bool {
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// markerInRoot checks metadata through a root-confined handle so a
// symlinked ancestor cannot lead the scan outside the permitted workspace.
func markerInRoot(root *os.Root, base, dir string, names ...string) bool {
	for _, name := range names {
		rel, err := filepath.Rel(base, filepath.Join(dir, name))
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		info, err := root.Lstat(rel)
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// locate finds the nearest workspace marker, optionally bounded by limit.
// Only marker metadata is inspected while walking ancestors.
func (l *workspaceLocator) locate(file, limit string) (root, pkg, label string) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", "", ""
	}
	if limit != "" {
		limit, err = filepath.Abs(limit)
		if err != nil || !withinRoot(limit, abs) {
			return "", "", ""
		}
	}
	dir := filepath.Dir(abs)
	cacheKey := dir + "\x00" + limit
	in, ok := l.places[cacheKey]
	if !ok {
		in = l.findPlace(dir, limit)
		l.places[cacheKey] = in
	}
	if in.root == "" {
		return "", "", ""
	}
	pkg, err = filepath.Rel(in.root, in.pkgDir)
	if err != nil {
		return "", "", ""
	}
	if pkg == "." {
		pkg = ""
	}
	label, err = filepath.Rel(in.pkgDir, abs)
	if err != nil || !filepath.IsLocal(label) {
		return "", "", ""
	}
	return in.root, filepath.ToSlash(pkg), filepath.ToSlash(label)
}

// findPlace looks for the workspace and the package of the files in dir.
func (l *workspaceLocator) findPlace(dir, limit string) place {
	var root string
	var boundary *os.Root
	var err error
	if limit != "" {
		boundary, err = os.OpenRoot(limit)
		if err != nil {
			return place{}
		}
		defer func() { _ = boundary.Close() }()
	}
	if boundary != nil {
		relative, relErr := filepath.Rel(limit, dir)
		if relErr != nil || (relative != "." && !filepath.IsLocal(relative)) {
			return place{}
		}
		for current := relative; ; current = filepath.Dir(current) {
			d := filepath.Join(limit, current)
			if markerInRoot(boundary, limit, d, "MODULE.bazel", "WORKSPACE.bazel", "WORKSPACE") {
				root = d
				break
			}
			if current == "." {
				break
			}
		}
	} else {
		root = l.rootAbove(dir)
	}
	if root == "" {
		return place{}
	}
	relDir, err := filepath.Rel(root, dir)
	if err != nil || !withinRoot(root, dir) {
		return place{}
	}
	var packageRoot *os.Root
	defer func() {
		if packageRoot != nil {
			_ = packageRoot.Close()
		}
	}()
	for rel := relDir; ; rel = filepath.Dir(rel) {
		d := filepath.Join(root, rel)
		isPackage, known := l.packages[d]
		if boundary != nil || !known {
			if packageRoot == nil {
				if packageRoot, err = openWorkspace(boundary, limit, root); err != nil {
					return place{}
				}
			}
			isPackage = markerInRoot(packageRoot, root, d, "BUILD.bazel", "BUILD")
			if boundary == nil {
				l.packages[d] = isPackage
			}
		}
		if isPackage {
			return place{root, d}
		}
		if rel == "." {
			return place{root, root}
		}
	}
}

// openWorkspace opens root, through the boundary at limit if there is one.
func openWorkspace(boundary *os.Root, limit, root string) (*os.Root, error) {
	if boundary == nil {
		return os.OpenRoot(root)
	}
	rel, err := filepath.Rel(limit, root)
	if err != nil {
		return nil, err
	}
	return boundary.OpenRoot(rel)
}

// rootAbove returns the nearest directory with a workspace marker, or "".
func (l *workspaceLocator) rootAbove(dir string) string {
	if root, ok := l.roots[dir]; ok {
		return root
	}
	root := ""
	if hasRegularMarker(dir, "MODULE.bazel", "WORKSPACE.bazel", "WORKSPACE") {
		root = dir
	} else if parent := filepath.Dir(dir); parent != dir {
		root = l.rootAbove(parent)
	}
	l.roots[dir] = root
	return root
}

// workspaceReader opens only regular files below root, limits source size and
// prevents symlinks from escaping the root. A nil root disables disk reads. The
// root is opened for the first read, because most files need none.
func workspaceReader(open func() *os.Root) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		name = filepath.FromSlash(name)
		if !filepath.IsLocal(name) || name == "." {
			return nil, os.ErrPermission
		}
		root := open()
		if root == nil {
			return nil, os.ErrPermission
		}
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", name)
		}
		const maxDependencyBytes = 8 << 20
		if st.Size() > maxDependencyBytes {
			return nil, fmt.Errorf("%s exceeds dependency size limit", name)
		}
		data, err := io.ReadAll(io.LimitReader(f, maxDependencyBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxDependencyBytes {
			return nil, fmt.Errorf("%s exceeds dependency size limit", name)
		}
		return source.WithoutBOM(data), nil
	}
}
