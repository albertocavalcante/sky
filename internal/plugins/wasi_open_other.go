//go:build !unix

package plugins

import (
	"errors"
	"os"
)

func wasiOpenReadOnly(_ *os.Root, _ string) (*os.File, error) {
	return nil, errors.New("WASI directory mounts are unsupported on this platform")
}

const wasiMountsSupported = false
