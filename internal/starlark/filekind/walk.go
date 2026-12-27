package filekind

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ExpandPath returns regular source files at path (either a single explicit
// file or all matching files discovered recursively under a directory).
//
// Explicit non-regular files (FIFOs, devices, sockets) always return an error.
// During directory traversal, symlinked roots are followed, hidden/excluded
// directories are skipped via SkipDirectory, and walked non-regular entries
// are either skipped (strictNonRegular == false) or reported as errors
// (strictNonRegular == true).
func ExpandPath(ctx context.Context, path string, isSource func(path string) bool, strictNonRegular bool, excludes ...string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		// An explicit non-regular file (FIFO, device, socket) could block
		// forever when read.
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: not a regular file", path)
		}
		return []string{path}, nil
	}

	// WalkDir does not follow a symlink given as the root, so a symlink to a
	// directory would yield nothing. A trailing separator makes it resolve.
	root := path
	if li, lerr := os.Lstat(path); lerr == nil && li.Mode()&os.ModeSymlink != 0 {
		root = path + string(os.PathSeparator)
	}

	var files []string
	var failures []error
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			failures = append(failures, err)
			return nil
		}
		if d.IsDir() {
			// Explicit roots are always searched.
			if p != root && SkipDirectory(d.Name(), excludes...) {
				return filepath.SkipDir
			}
			return nil
		}
		if isSource(p) {
			if isRegularEntry(p, d) {
				files = append(files, p)
			} else if strictNonRegular {
				failures = append(failures, fmt.Errorf("%s: not a regular file", p))
			}
		}
		return nil
	})
	return files, errors.Join(append(failures, err)...)
}

// isRegularEntry reports whether a walked entry is a regular file, following
// symlinks. FIFOs, devices and sockets named like a source file are skipped
// because reading them can block forever. A dangling link is skipped; other
// stat errors keep the entry so reading it reports the error.
func isRegularEntry(path string, d os.DirEntry) bool {
	if d.Type()&os.ModeSymlink == 0 {
		return d.Type().IsRegular()
	}
	st, err := os.Stat(path)
	if err != nil {
		return !os.IsNotExist(err)
	}
	return st.Mode().IsRegular()
}
