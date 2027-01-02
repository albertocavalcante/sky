package atomicdir

import "golang.org/x/sys/windows"

// Publish moves a staged directory to a new name without replacing an
// existing entry. Both paths must be in a trusted parent directory.
func Publish(stage, name string) error {
	from, err := windows.UTF16PtrFromString(stage)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}
