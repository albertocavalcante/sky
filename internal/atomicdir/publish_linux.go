package atomicdir

import "golang.org/x/sys/unix"

// Publish moves a staged directory to a new name without replacing an
// existing entry. Both paths must be in a trusted parent directory.
func Publish(stage, name string) error {
	return unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, name, unix.RENAME_NOREPLACE)
}
