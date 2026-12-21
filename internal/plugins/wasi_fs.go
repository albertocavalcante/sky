package plugins

import (
	"fmt"
	"io"
	"io/fs"
	"os"
)

// wasiRootFS exposes only read operations through a root-confined file system.
// The caller must trust the selected tree and its administrators: special-file
// checks do not make opening device nodes safe against concurrent replacement.
type wasiRootFS struct{ root *os.Root }

func (f wasiRootFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	info, err := f.root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return nil, fmt.Errorf("open %q: unsupported file type", name)
	}
	file, err := wasiOpenReadOnly(f.root, name)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !actual.Mode().IsRegular() && !actual.IsDir() {
		_ = file.Close()
		return nil, fmt.Errorf("open %q: unsupported file type", name)
	}
	return &wasiReadFile{file: file}, nil
}

type wasiReadFile struct{ file *os.File }

func (f *wasiReadFile) Read(p []byte) (int, error) { return f.file.Read(p) }
func (f *wasiReadFile) Close() error               { return f.file.Close() }
func (f *wasiReadFile) Stat() (fs.FileInfo, error) { return f.file.Stat() }
func (f *wasiReadFile) Seek(offset int64, whence int) (int64, error) {
	return f.file.Seek(offset, whence)
}
func (f *wasiReadFile) ReadDir(n int) ([]fs.DirEntry, error) { return f.file.ReadDir(n) }

var _ io.Seeker = (*wasiReadFile)(nil)
var _ fs.ReadDirFile = (*wasiReadFile)(nil)
