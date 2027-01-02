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
	f, size, err := openRegular(path, os.Stat, os.OpenFile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readAll(io.LimitReader(f, limit), min(size, limit))
}

// maxReadHint is the largest buffer that is allocated before anything is read.
const maxReadHint = 16 << 20

// readAll is io.ReadAll with a hint of the size. The hint can be wrong: a file can
// change, one in /proc has the size 0, and a sparse one can claim any size.
func readAll(r io.Reader, size int64) ([]byte, error) {
	if size > maxReadHint {
		return io.ReadAll(r)
	}
	data := make([]byte, size+1) // one more byte to see the end
	n, err := io.ReadFull(r, data)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return data[:n], nil
	}
	if err != nil {
		return data[:n], err
	}
	rest, err := io.ReadAll(r)
	return append(data, rest...), err
}

// OpenRegularFile opens a file for reading as ReadRegularFile does.
func OpenRegularFile(path string) (*os.File, error) {
	f, _, err := openRegular(path, os.Stat, os.OpenFile)
	return f, err
}

// OpenRegularFileIn is OpenRegularFile for a path that must stay inside root.
func OpenRegularFileIn(root *os.Root, path string) (*os.File, error) {
	f, _, err := openRegular(path, root.Stat, root.OpenFile)
	return f, err
}

var errNotRegular = errors.New("not a regular file")

// openRegular also returns the size of the file.
func openRegular(path string, stat func(string) (os.FileInfo, error), open func(string, int, os.FileMode) (*os.File, error)) (*os.File, int64, error) {
	info, err := stat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errNotRegular
	}
	f, err := open(path, os.O_RDONLY|sourceReadFlags(), 0)
	if err != nil {
		return nil, 0, err
	}
	info, err = f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errNotRegular
	}
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}
