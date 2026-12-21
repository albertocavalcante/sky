//go:build unix

package plugins

import (
	"os"
	"syscall"
)

func wasiOpenReadOnly(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

const wasiMountsSupported = true
