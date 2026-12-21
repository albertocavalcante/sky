package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Keep the original file alive while renaming or cleaning up. The held
// identity prevents its file ID from being recycled if the path is replaced.
func holdTempIdentity(tmp *os.File, expected fs.FileInfo) (func(), error) {
	path, err := windows.UTF16PtrFromString(tmp.Name())
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), tmp.Name())
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, errors.New("invalid identity handle")
	}
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(expected, actual) {
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("temporary file was replaced")
	}
	return func() { _ = f.Close() }, nil
}

// cleanupTemp deletes only the file created by WriteExact. Open the reparse
// point itself, verify its identity, and delete through the verified handle;
// a path-based chmod or remove could act on a substituted file.
func cleanupTemp(name string, expected fs.FileInfo) error {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(path, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open temporary file for cleanup: %w", err)
	}
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		_ = windows.CloseHandle(h)
		return errors.New("invalid temporary file handle")
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return err
	}
	if !actual.Mode().IsRegular() || !os.SameFile(expected, actual) {
		return fmt.Errorf("temporary file %s was replaced before cleanup", name)
	}
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	err = windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	if err == nil {
		return f.Close()
	}
	// Older Windows filesystems may not implement FileDispositionInfoEx.
	// Clear the attribute on the already verified handle and request the
	// original delete-on-close disposition, never acting on the path again.
	if err := f.Chmod(0600); err != nil {
		return fmt.Errorf("make temporary file removable: %w", err)
	}
	deleteFile := byte(1)
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &deleteFile, 1); err != nil {
		return fmt.Errorf("delete temporary file: %w", err)
	}
	return f.Close()
}
