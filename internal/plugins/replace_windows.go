package plugins

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Windows may briefly refuse replacement while a reader or antivirus holds
// a handle without delete sharing. Retry only those transient errors and
// never remove the live binary to make a rename succeed.
func replacePluginBinary(oldPath, newPath string) error {
	deadline := time.Now().Add(250 * time.Millisecond)
	for {
		err := os.Rename(oldPath, newPath)
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}
