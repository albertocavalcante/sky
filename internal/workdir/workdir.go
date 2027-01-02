// Package workdir makes many paths absolute for the price of one look at the working
// directory.
package workdir

import (
	"path/filepath"
	"runtime"
	"sync"
)

// Dir is the working directory at its first use. The zero value is ready. It is for one
// run of a tool, and safe for concurrent use.
//
// filepath.Abs asks the system for the directory each time, which takes two calls that
// wait for each other when several goroutines make them.
type Dir struct {
	once sync.Once
	path string // "" if it is not known
}

// Abs is like filepath.Abs, for paths relative to the directory. It is filepath.Abs if d
// is nil.
func (d *Dir) Abs(path string) (string, error) {
	// On Windows a path such as \x or C:x depends on more than the directory.
	if d == nil || filepath.IsAbs(path) || runtime.GOOS == "windows" {
		return filepath.Abs(path)
	}
	d.once.Do(func() { d.path, _ = filepath.Abs(".") })
	if d.path == "" {
		return filepath.Abs(path)
	}
	return filepath.Join(d.path, path), nil
}
