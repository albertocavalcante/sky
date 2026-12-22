// Package reportpath names files in reports that tools write for other tools.
// Such a report is compared between machines, uploaded and shared, so it should
// not say where the checkout is.
package reportpath

import (
	"os"
	"path/filepath"
)

// Name returns the name of a file for a report: relative to the working
// directory and with "/" if the file is below it. Any other file keeps its
// path, because readers find a file outside their project only by a full path.
func Name(path string) string {
	if dir, err := os.Getwd(); err == nil {
		if name, ok := below(dir, path); ok {
			return name
		}
	}
	return path
}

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

// below returns path relative to dir. If dir has several spellings, for example
// through a symlink, any of them will do. Symlinks below dir keep their name.
func below(dir, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	if name, err := filepath.Rel(dir, path); err == nil && name != "." && filepath.IsLocal(name) {
		return filepath.ToSlash(name), true
	}
	want, err := os.Stat(dir)
	if err != nil {
		return "", false
	}
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		if info, err := os.Stat(parent); err == nil && os.SameFile(info, want) {
			name, err := filepath.Rel(parent, path)
			return filepath.ToSlash(name), err == nil
		}
		if parent == filepath.Dir(parent) {
			return "", false
		}
	}
}
