package buildtools

import (
	"bytes"
	"errors"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/warn"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// fileSet names the loaded files that a check needs to see. The others look
// unreadable to it, which saves parsing them.
type fileSet int

const (
	allFiles fileSet = iota
	deprecatedFiles
	privateFiles
)

// loads gives the checks of one file the files that it loads.
type loads struct {
	readFile func(string) ([]byte, error)
	root     string
	cache    *loadCache
	limit    int64
}

// loadsOf returns nil if the rules may not read files.
func loadsOf(pass *linter.Pass) *loads {
	if pass.ReadFile == nil {
		return nil
	}
	return &loads{
		readFile: pass.ReadFile,
		root:     pass.ReadRoot,
		cache:    linter.RunShared(pass, newLoadCache),
		limit:    pass.LoadCacheBytes,
	}
}

// reader returns a reader for one check. It must not be kept for a later check.
func (l *loads) reader(set fileSet) *warn.FileReader {
	return l.cache.reader(readerKey{l.root, set}, l.readFile, l.limit)
}

// loadCache keeps the parsed loaded files of a run. Many files load the same
// ones. No check changes a loaded file; TestLoadedTreesStayUnchanged watches that.
type loadCache struct {
	readers  map[readerKey]*warn.FileReader
	readFile func(string) ([]byte, error) // of the file that is linted now
	size     int64                        // about the memory of the readers
}

type readerKey struct {
	root string
	set  fileSet
}

func newLoadCache() *loadCache {
	return &loadCache{readers: make(map[readerKey]*warn.FileReader)}
}

const (
	// treeBytesPerSourceByte is about how much memory buildtools' tree takes.
	treeBytesPerSourceByte = 16
	// entryBytes is about the memory of an entry without a tree.
	entryBytes = 256
)

// reader returns the reader for key. A warn.FileReader cannot forget a single
// file, so a cache over the limit starts again. Files are linted directory by
// directory, so the files that the next ones load are soon back. One check can
// exceed the limit by the files that it loads itself.
func (c *loadCache) reader(key readerKey, readFile func(string) ([]byte, error), limit int64) *warn.FileReader {
	c.readFile = readFile
	if c.size >= limit {
		clear(c.readers)
		c.size = 0
	}
	if r := c.readers[key]; r != nil {
		return r
	}
	r := warn.NewFileReader(func(name string) ([]byte, error) {
		data, err := key.set.read(name, c.readFile)
		c.size += entryBytes
		if err == nil {
			stats.loads.Add(1)
			c.size += int64(len(data)) * treeBytesPerSourceByte
		}
		return data, err
	})
	c.readers[key] = r
	return r
}

// read reads the file, or returns an error if it is not in the set.
func (s fileSet) read(name string, readFile func(string) ([]byte, error)) ([]byte, error) {
	switch s {
	case deprecatedFiles:
		return onlyDeprecated(readFile)(name)
	case privateFiles:
		return onlyPrivate(readFile)(name)
	default:
		return readFile(name)
	}
}

// onlyDeprecated leaves out the files that cannot have a deprecated function.
// Upstream parses each file that it gets, and ignores a file that it cannot read.
func onlyDeprecated(readFile func(string) ([]byte, error)) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		data, err := readFile(name)
		// An escape in a docstring can hide the word.
		if err == nil && !bytes.Contains(data, []byte("Deprecated")) && !bytes.ContainsRune(data, '\\') {
			return nil, errNotDeprecated
		}
		return data, err
	}
}

// onlyPrivate leaves out the files that bzl-visibility reports in no case.
// Upstream parses every loaded file before it looks at the path.
func onlyPrivate(readFile func(string) ([]byte, error)) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		if !strings.Contains(name, "internal") && !strings.Contains(name, "private") {
			return nil, errNotPrivate
		}
		return readFile(name)
	}
}

var errNotPrivate = errors.New("not a private file")

var errNotDeprecated = errors.New("no deprecated function")
