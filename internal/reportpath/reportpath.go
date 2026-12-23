// Package reportpath names files in reports that tools write for other tools.
// Such a report is compared between machines, uploaded and shared, so it should
// not say where the checkout is.
package reportpath

import (
	"os"
	"path/filepath"
	"sync"
)

// Names gives the names of files for the reports of one run. It remembers the
// working directory and where other directories are, so it must not outlive the
// run. It is safe for concurrent use.
type Names struct {
	dir  string   // "" if it is not known
	dirs sync.Map // directory outside dir, as text, to its path below dir or nil
}

// New returns the names for a run in the current working directory.
func New() *Names {
	dir, err := os.Getwd()
	if err != nil {
		dir = ""
	}
	return &Names{dir: dir}
}

// Name returns the name of a file for a report: relative to the working
// directory and with "/" if the file is below it. Any other file keeps its
// path, because readers find a file outside their project only by a full path.
//
// It is for reading. To find or compare files, use their paths.
func (n *Names) Name(path string) string {
	if n.dir == "" || path == "" {
		return path
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(n.dir, abs)
	}
	if name, ok := inside(n.dir, abs); ok {
		return name
	}
	parent := filepath.Dir(abs)
	rel, ok := n.dirs.Load(parent)
	if !ok {
		rel = nil
		if found, ok := alias(n.dir, parent); ok {
			rel = found
		}
		n.dirs.Store(parent, rel)
	}
	if rel, ok := rel.(string); ok {
		return filepath.ToSlash(filepath.Join(rel, filepath.Base(abs)))
	}
	return path
}

// Name is the name of a single file. A run with many files uses Names.
func Name(path string) string { return New().Name(path) }

// Annotation returns the name of a file for an annotation of GitHub Actions. The
// runner reads a relative name from the root of the checkout, also in a step that
// runs in another directory:
// https://github.com/actions/runner/blob/main/src/Runner.Worker/ActionCommandManager.cs
func Annotation(path string) string {
	root := os.Getenv("GITHUB_WORKSPACE")
	if root == "" {
		return Name(path)
	}
	if name, ok := below(root, path); ok {
		return name
	}
	// A relative name would point to a file of the checkout.
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// below returns path relative to dir, with any spelling of dir.
func below(dir, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	if name, ok := inside(dir, path); ok {
		return name, true
	}
	rel, ok := alias(dir, filepath.Dir(path))
	return filepath.ToSlash(filepath.Join(rel, filepath.Base(path))), ok
}

// inside returns the absolute path relative to dir, comparing them as text.
func inside(dir, path string) (string, bool) {
	name, err := filepath.Rel(dir, path)
	if err != nil || name == "." || !filepath.IsLocal(name) {
		return "", false
	}
	return filepath.ToSlash(name), true
}

// alias returns the directory path relative to dir if path or a directory above
// it is another spelling of dir, for example through a symlink. Symlinks below
// dir keep their name.
func alias(dir, path string) (string, bool) {
	want, err := os.Stat(dir)
	if err != nil {
		return "", false
	}
	for parent := path; ; parent = filepath.Dir(parent) {
		if info, err := os.Stat(parent); err == nil && os.SameFile(info, want) {
			rel, err := filepath.Rel(parent, path)
			return rel, err == nil
		}
		if parent == filepath.Dir(parent) {
			return "", false
		}
	}
}
