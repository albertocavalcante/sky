// Package atomicfile replaces files atomically without ever exposing content
// at a wider permission than the final one.
package atomicfile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
// not, Replace fails naming the directory and leaves everything
// untouched. The fsync costs a few milliseconds per file (about 5 ms on macOS,
// which flushes the drive cache) and is what makes a crash leave either the old
// or the new content.
//
// The replacement is a new file. Only the permission bits are preserved: not the
// inode (so extra hard links keep the old content), the owner and group when
// they differ from the caller's, extended attributes and ACLs, or the
// setuid/setgid/sticky bits.
func Replace(path string, data []byte, perm os.FileMode) error {
	existed := false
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
			return fmt.Errorf("%s is %s, not a regular file", path, kind(fi.Mode()))
		}
		existed = true
		// The target could be swapped for a FIFO after the Lstat; O_NONBLOCK
		// makes that open fail (ENXIO) instead of blocking.
		f, err := os.OpenFile(target, os.O_WRONLY|openNonblock, 0)
		if err != nil {
			return err
		}
		_ = f.Close()
	}
	if err := Write(target, data, perm); err != nil {
		return explainWriteError(err, target, existed)
	}
	return nil
}

// explainWriteError rewrites a failure to create the temporary file in the
// target's directory, which would otherwise name a hidden temp file. Every
// other error (rename, write, sync) is returned unchanged.
func explainWriteError(err error, target string, existed bool) error {
	dir := filepath.Dir(target)
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != "open" || filepath.Dir(pe.Path) != dir || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if base := filepath.Base(pe.Path); !strings.HasPrefix(base, ".t") && !strings.HasPrefix(base, ".u") {
		return err
	}
	what := "write " + filepath.Base(target)
	if existed {
		what = "replace " + filepath.Base(target)
	}
	return fmt.Errorf("directory %s is not writable (a temporary file is needed to %s atomically): %w", dir, what, pe.Err)
}

// kind names a non-regular file type for error messages.
func kind(m os.FileMode) string {
	switch {
	case m.IsDir():
		return "a directory"
	case m&os.ModeNamedPipe != 0:
		return "a FIFO"
	case m&os.ModeSocket != 0:
		return "a socket"
	case m&os.ModeDevice != 0:
		return "a device"
	default:
		return "a special file"
	}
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
	identity, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		return err
	}
	releaseIdentity, err := holdTempIdentity(tmp, identity)
	if err != nil {
		_ = tmp.Close()
		return fmt.Errorf("hold identity of temporary file %s: %w", name, err)
	}
	defer releaseIdentity()
	fail := func(err error) error {
		_ = tmp.Close()
		return errors.Join(err, cleanupTemp(name, identity))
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
		return errors.Join(err, cleanupTemp(name, identity))
	}
	if err := os.Rename(name, path); err != nil {
		return errors.Join(err, cleanupTemp(name, identity))
	}
	return nil
}

func finalMode(dir, path string, perm os.FileMode) (os.FileMode, error) {
	fi, err := os.Stat(path)
	if err == nil {
		return fi.Mode().Perm(), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	return probeMode(dir, perm, rand.Reader)
}

// probeMode creates an empty exclusive file with the requested bits plus
// owner-write. The added bit makes cleanup possible on Windows even when the
// requested mode is read-only; masking it out restores the requested mode.
func probeMode(dir string, perm os.FileMode, random io.Reader) (os.FileMode, error) {
	for range 100 {
		var randomBytes [5]byte
		if _, err := io.ReadFull(random, randomBytes[:]); err != nil {
			return 0, fmt.Errorf("probing umask: %w", err)
		}
		name := filepath.Join(dir, ".u"+hex.EncodeToString(randomBytes[:]))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm|0200)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("probing umask: %w", err)
		}
		fi, statErr := f.Stat()
		closeErr := f.Close()
		removeErr := os.Remove(name)
		if err := errors.Join(statErr, closeErr, removeErr); err != nil {
			return 0, fmt.Errorf("probing umask: %w", err)
		}
		return fi.Mode().Perm() & perm.Perm(), nil
	}
	return 0, fmt.Errorf("probing umask: %w", fs.ErrExist)
}
