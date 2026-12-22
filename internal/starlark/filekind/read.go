package filekind

import (
	"errors"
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
	f, err := OpenRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit))
}

// OpenRegularFile opens a file for reading as ReadRegularFile does.
func OpenRegularFile(path string) (*os.File, error) {
	return openRegular(path, os.Stat, os.OpenFile)
}

// OpenRegularFileIn is OpenRegularFile for a path that must stay inside root.
func OpenRegularFileIn(root *os.Root, path string) (*os.File, error) {
	return openRegular(path, root.Stat, root.OpenFile)
}

var errNotRegular = errors.New("not a regular file")

func openRegular(path string, stat func(string) (os.FileInfo, error), open func(string, int, os.FileMode) (*os.File, error)) (*os.File, error) {
	info, err := stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	f, err := open(path, os.O_RDONLY|sourceReadFlags(), 0)
	if err != nil {
		return nil, err
	}
	info, err = f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errNotRegular
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
