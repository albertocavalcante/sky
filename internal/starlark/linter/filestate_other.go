//go:build !darwin && !linux

package linter

import (
	"io/fs"
	"os"
)

// hasChangeTime is false because no time is known here that a program cannot set.
// So a rule has to read a file to see whether it changed.
const hasChangeTime = false

func changeOf(fs.FileInfo) (dev, ino uint64, change int64, ok bool) {
	return 0, 0, 0, false
}

func keepsChangeTime(*os.File) bool { return false }
