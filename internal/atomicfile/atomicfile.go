// Package atomicfile replaces files atomically without exposing content at a
// wider permission than the final one. Destination directories must be trusted:
// pathname checks and renames cannot prevent races with another directory writer.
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
	"runtime"
	"strings"
)

// Write atomically replaces path with data, preserving an existing mode or
// applying perm subject to umask for a new file. Its destination directory must
// be trusted: another actor able to mutate it can race path-based operations.
func Write(path string, data []byte, perm os.FileMode) error {
	fi, err := os.Stat(path)
	if err == nil {
		return writeTemp(path, data, fi.Mode().Perm(), false)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return writeTemp(path, data, perm, true)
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
// setuid/setgid/sticky bits. As with Write, the destination directory must be
// trusted; an actor able to replace entries can race pathname checks and rename.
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
	if base := filepath.Base(pe.Path); !strings.HasPrefix(base, ".t") {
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
	return writeTemp(path, data, mode, false)
}

func writeTemp(path string, data []byte, mode os.FileMode, applyUmask bool) error {
	if runtime.GOOS != "windows" {
		return writeTempRelative(path, data, mode, applyUmask)
	}
	return writeTempLegacy(path, data, mode, applyUmask)
}

func writeTempLegacy(path string, data []byte, mode os.FileMode, applyUmask bool) error {
	dir := filepath.Dir(path)
	createMode := os.FileMode(0600)
	if applyUmask {
		createMode = mode.Perm() | 0200
	}
	tmp, err := createTemp(dir, createMode, rand.Reader)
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
	fail := func(err error) error { _ = tmp.Close(); return errors.Join(err, cleanupTemp(name, identity)) }
	if applyUmask {
		mode = identity.Mode().Perm() & mode.Perm()
	}
	// Set the final permission before any content is exposed.
	if err := tmp.Chmod(mode); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := verifyTempIdentity(name, identity); err != nil {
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

// writeTempRelative keeps all temporary operations relative to an open
// destination directory. This avoids exceeding PATH_MAX for a temporary name
// when the destination itself is already at that limit. Windows retains the
// handle-based cleanup implementation below.
func writeTempRelative(path string, data []byte, mode os.FileMode, applyUmask bool) error {
	dir := filepath.Dir(path)
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrPermission) {
		// Opening a directory requires read permission on some Unix systems;
		// creating a file only needs write and search permission. Preserve
		// existing support for such directories with the atomic legacy path.
		return writeTempLegacy(path, data, mode, applyUmask)
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	createMode := os.FileMode(0600)
	if applyUmask {
		createMode = mode.Perm() | 0200
	}
	var tmp *os.File
	var name string
	for range 100 {
		var randomBytes [5]byte
		if _, err := io.ReadFull(rand.Reader, randomBytes[:]); err != nil {
			return fmt.Errorf("create temporary file: %w", err)
		}
		name = ".t" + hex.EncodeToString(randomBytes[:])
		tmp, err = root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, createMode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			// Preserve the original full path in the error for callers that
			// report failures to create the sibling in a read-only directory.
			var pe *fs.PathError
			if errors.As(err, &pe) {
				return &fs.PathError{Op: pe.Op, Path: filepath.Join(dir, name), Err: pe.Err}
			}
			return err
		}
		break
	}
	if tmp == nil {
		return fmt.Errorf("create temporary file: %w", fs.ErrExist)
	}
	identity, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		return err
	}
	fullPathError := func(err error) error {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			return &fs.PathError{Op: pe.Op, Path: filepath.Join(dir, name), Err: pe.Err}
		}
		return err
	}
	verify := func() error {
		actual, err := root.Lstat(name)
		if err != nil {
			return fmt.Errorf("inspect temporary file: %w", fullPathError(err))
		}
		if !actual.Mode().IsRegular() || !os.SameFile(identity, actual) {
			return fmt.Errorf("temporary file %s was replaced", filepath.Join(dir, name))
		}
		return nil
	}
	cleanup := func() error {
		if err := verify(); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		return fullPathError(root.Remove(name))
	}
	fail := func(err error) error { _ = tmp.Close(); return errors.Join(err, cleanup()) }
	if applyUmask {
		mode = identity.Mode().Perm() & mode.Perm()
	}
	if err := tmp.Chmod(mode); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := verify(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return errors.Join(err, cleanup())
	}
	if err := root.Rename(name, filepath.Base(path)); err != nil {
		var le *os.LinkError
		if errors.As(err, &le) {
			err = &os.LinkError{Op: le.Op, Old: filepath.Join(dir, name), New: path, Err: le.Err}
		}
		return errors.Join(err, cleanup())
	}
	return nil
}

// verifyTempIdentity catches an observed substitution before publication. It
// cannot close the remaining pathname race against a directory writer.
func verifyTempIdentity(name string, expected fs.FileInfo) error {
	actual, err := os.Lstat(name)
	if err != nil {
		return fmt.Errorf("inspect temporary file: %w", err)
	}
	if !actual.Mode().IsRegular() || !os.SameFile(expected, actual) {
		return fmt.Errorf("temporary file %s was replaced", name)
	}
	return nil
}

// createTemp opens the actual output exclusively; collisions never modify the
// colliding entry. The requested mode is filtered by the process umask.
func createTemp(dir string, mode os.FileMode, random io.Reader) (*os.File, error) {
	for range 100 {
		var randomBytes [5]byte
		if _, err := io.ReadFull(random, randomBytes[:]); err != nil {
			return nil, fmt.Errorf("create temporary file: %w", err)
		}
		name := filepath.Join(dir, ".t"+hex.EncodeToString(randomBytes[:]))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, mode.Perm())
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return f, nil
	}
	return nil, fmt.Errorf("create temporary file: %w", fs.ErrExist)
}
