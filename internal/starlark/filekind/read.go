package filekind

import (
	"fmt"
	"io"
	"math"
	"os"
)

// maxConfigBytes is far above the size of any configuration.
const maxConfigBytes = 1 << 20

// ReadConfigFile is ReadRegularFile for a configuration, which is small. It comes
// with the source tree, so what is at the path may change at any time.
func ReadConfigFile(path string) ([]byte, error) {
	data, err := readRegularFile(path, maxConfigBytes+1)
	if err == nil && len(data) > maxConfigBytes {
		return nil, fmt.Errorf("too large (limit %d bytes)", maxConfigBytes)
	}
	return data, err
}

// ReadRegularFile refuses special files. On Unix, nonblocking open also avoids
// hanging if a regular file is replaced by a FIFO between stat and open.
func ReadRegularFile(path string) ([]byte, error) {
	return readRegularFile(path, math.MaxInt64)
}

func readRegularFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|sourceReadFlags(), 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	return io.ReadAll(io.LimitReader(f, limit))
}
