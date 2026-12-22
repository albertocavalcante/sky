package dialectfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const (
	// maxTotal is the limit for the text of all dialect files of a project.
	maxTotal = 4 << 20

	// maxTotalPatterns is the limit for their file patterns. Tools compare each of
	// them with the name of every file.
	maxTotalPatterns = 200
)

// Read reads a file that the user named on the command line. It can be anywhere.
func Read(name string) (*File, error) {
	f, err := filekind.OpenRegularFile(name)
	if err != nil {
		return nil, fmt.Errorf("dialect file %s: %w", name, cause(err))
	}
	file, _, err := read(name, f)
	return file, err
}

// ReadProject reads the files that the configuration in dir names. The paths use "/"
// and must stay inside dir, also through symbolic links, because the project may
// come from a stranger. With an error, which is about the first bad file, it still
// returns the good ones.
func ReadProject(dir string, names []string) ([]*File, error) {
	if len(names) == 0 {
		return nil, nil
	}
	if len(names) > maxFiles {
		return nil, fmt.Errorf("more than %d dialect files", maxFiles)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("dialect files: %w", err)
	}
	defer func() { _ = root.Close() }()
	var files []*File
	var firstErr error
	total, patterns := 0, 0
	for _, name := range names {
		file, size, err := readIn(root, dir, name)
		if total += size; total > maxTotal {
			return files, fmt.Errorf("the dialect files are larger than %d bytes together", maxTotal)
		}
		if err == nil {
			if patterns += len(file.Patterns); patterns > maxTotalPatterns {
				return files, file.errorf("the dialect files have more than %d file patterns together", maxTotalPatterns)
			}
			files = append(files, file)
		} else if firstErr == nil {
			firstErr = err
		}
	}
	return files, firstErr
}

func readIn(root *os.Root, dir, name string) (*File, int, error) {
	local, err := filepath.Localize(name)
	if err != nil {
		return nil, 0, fmt.Errorf(`dialect file %q: must be a path below the directory of the config file, with "/" between directories`, name)
	}
	f, err := filekind.OpenRegularFileIn(root, local)
	if err != nil {
		return nil, 0, fmt.Errorf("dialect file %s: %w", filepath.Join(dir, local), cause(err))
	}
	return read(filepath.Join(dir, local), f)
}

// read parses and closes an open file.
func read(name string, f *os.File) (*File, int, error) {
	defer func() { _ = f.Close() }()
	text, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, 0, fmt.Errorf("dialect file %s: %w", name, cause(err))
	}
	file, err := Parse(name, text)
	return file, len(text), err
}

// cause drops the operation and path of a file system error, which the caller adds.
func cause(err error) error {
	if pathErr := (*fs.PathError)(nil); errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}
