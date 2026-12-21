//go:build !windows

package atomicfile

import (
	"io/fs"
	"os"
)

func cleanupTemp(name string, _ fs.FileInfo) error { return os.Remove(name) }

func holdTempIdentity(_ *os.File, _ fs.FileInfo) (func(), error) { return func() {}, nil }
