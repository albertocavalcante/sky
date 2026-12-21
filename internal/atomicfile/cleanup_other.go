//go:build !windows

package atomicfile

import (
	"errors"
	"io/fs"
	"os"
)

// A same-file check avoids removing an observed replacement. Pathname
// removal still requires a trusted directory because this check can race.
func cleanupTemp(name string, expected fs.FileInfo) error {
	if err := verifyTempIdentity(name, expected); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.Remove(name)
}

func holdTempIdentity(_ *os.File, _ fs.FileInfo) (func(), error) { return func() {}, nil }
