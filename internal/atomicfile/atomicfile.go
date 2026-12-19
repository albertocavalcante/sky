// Package atomicfile replaces files atomically without ever exposing content
// at a wider permission than the final one.
package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Write atomically replaces path with data. The temporary file is created
// exclusively (mode 0600) next to path with the shortest practical name (".t"
// plus the unique suffix), so any destination that fits the path limit also
// fits its temporary file. It is chmodded to its final mode before any content
// is written, then renamed into place. An existing destination keeps its
// permission bits; a new one gets perm subject to the process umask.
func Write(path string, data []byte, perm os.FileMode) error {
	mode, err := finalMode(filepath.Dir(path), path, perm)
	if err != nil {
		return err
	}
	return WriteExact(path, data, mode)
}

// Replace is Write for files that are edited in place (formatters, autofix).
//
// It follows symlinks, so a symlinked path stays a symlink and its target
// receives the new content. It refuses an existing target that is not a regular
// file (FIFO, device, directory) and one the caller cannot open for writing
// (mode bits, ACLs, immutable flags and the Windows read-only attribute are all
// honoured), exactly as an in-place write would. A dangling symlink is an error.
//
// The original bytes survive any failure, because nothing is truncated: the
// content goes to a temporary file in the target's directory, is fsynced and
// renamed over the target. The directory must therefore be writable; if it is
// not, Replace fails naming the file and the directory and leaves everything
// untouched. The fsync costs a few milliseconds per file (about 5 ms on macOS,
// which flushes the drive cache) and is what makes a crash leave either the old
// or the new content.
//
// The replacement is a new file. Only the permission bits are preserved: not the
// inode (so extra hard links keep the old content), the owner and group when
// they differ from the caller's, extended attributes and ACLs, or the
// setuid/setgid/sticky bits.
func Replace(path string, data []byte, perm os.FileMode) error {
	target, err := filepath.EvalSymlinks(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, lerr := os.Lstat(path); lerr == nil {
			return fmt.Errorf("%s is a dangling symlink: %w", path, err)
		}
		target = path // no such file yet: create it
	case err != nil:
		return err
	default:
		fi, err := os.Lstat(target)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file (%s)", path, fi.Mode().Type())
		}
		// Lstat said regular, so this open cannot block on a FIFO.
		f, err := os.OpenFile(target, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_ = f.Close()
	}
	if err := Write(target, data, perm); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("directory %s is not writable (a temporary file is needed to replace %s atomically): %w",
				filepath.Dir(target), filepath.Base(target), fs.ErrPermission)
		}
		return err
	}
	return nil
}

// WriteExact atomically replaces path with data and gives the new file
// exactly mode (no umask, no inspection of the existing destination). The
// mode is set on the open temporary file before any content is written and
// before the rename, so no path-based chmod is needed afterwards.
func WriteExact(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".t*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	// The temp file is 0600 here, so nothing is readable yet. A wider final
	// mode is applied before the content is written (a narrower one is
	// already satisfied).
	if err := tmp.Chmod(mode); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	// Flush to disk before the rename so a crash cannot leave the new name
	// pointing at empty or partial content.
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func finalMode(dir, path string, perm os.FileMode) (os.FileMode, error) {
	if fi, err := os.Stat(path); err == nil {
		return fi.Mode().Perm(), nil
	}
	// New file: learn the umask-applied mode by creating a probe file.
	probe, err := os.CreateTemp(dir, ".u*")
	if err != nil {
		return 0, err
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	// CreateTemp forces 0600, so emulate the umask with a plain create.
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return 0, fmt.Errorf("probing umask: %w", err)
	}
	fi, err := f.Stat()
	_ = f.Close()
	_ = os.Remove(name)
	if err != nil {
		return 0, err
	}
	return fi.Mode().Perm(), nil
}
