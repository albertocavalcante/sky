package buildtools

import (
	"bytes"
	"errors"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/labels"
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

type multiFileCheck func(*build.File, *warn.FileReader) []*warn.LinterFinding

// run runs check on f with the files of the set. The result is the same as with a
// new reader.
func (l *loads) run(f *build.File, set fileSet, check multiFileCheck) []*warn.LinterFinding {
	key := readerKey{l.root, set}
	reader := l.cache.reader(key, l.readFile, l.limit)
	agreed := reader.agree(f, f.Pkg)
	findings := check(f, reader.FileReader)
	if agreed && reader.agreeOnNew() {
		return findings
	}
	// The check may have used a tree that has the package of another label. Run it
	// again with a reader of its own, and start again for the next file.
	delete(l.cache.readers, key)
	return check(f, warn.NewFileReader(func(name string) ([]byte, error) {
		return set.read(name, l.readFile)
	}))
}

// loadCache keeps the parsed loaded files of a run. Many files load the same
// ones. No check changes a loaded file; TestLoadedTreesStayUnchanged watches that.
type loadCache struct {
	readers  map[readerKey]*sharedReader
	readFile func(string) ([]byte, error) // of the file that is linted now
	size     int64                        // about the memory of the readers
}

type readerKey struct {
	root string
	set  fileSet
}

func newLoadCache() *loadCache {
	return &loadCache{readers: make(map[readerKey]*sharedReader)}
}

const (
	// treeBytesPerSourceByte is about how much memory buildtools' tree takes.
	treeBytesPerSourceByte = 16
	// entryBytes is about the memory of an entry without a tree.
	entryBytes = 256
)

// sharedReader is a reader for the checks of many files.
//
// A warn.FileReader finds a file by its path, but the tree that it returns has the
// package of the first label that asked. //:a/b.bzl and //a:b.bzl have one path and
// two packages, and the relative loads of the tree depend on the package. So all
// labels must agree on the package of each path.
type sharedReader struct {
	*warn.FileReader
	cache    *loadCache
	packages map[string]string // by path, for each label seen
	added    []string          // the files parsed since the last agreeOnNew
}

// reader returns the reader for key. A warn.FileReader cannot forget a single
// file, so a cache over the limit starts again. Files are linted directory by
// directory, so the files that the next ones load are soon back. One check can
// exceed the limit by the files that it loads itself.
func (c *loadCache) reader(key readerKey, readFile func(string) ([]byte, error), limit int64) *sharedReader {
	c.readFile = readFile
	if c.size >= limit {
		clear(c.readers)
		c.size = 0
	}
	if r := c.readers[key]; r != nil {
		return r
	}
	r := &sharedReader{cache: c, packages: make(map[string]string)}
	r.FileReader = warn.NewFileReader(func(name string) ([]byte, error) {
		data, err := key.set.read(name, c.readFile)
		c.size += entryBytes
		if err == nil {
			stats.loads.Add(1)
			c.size += int64(len(data)) * treeBytesPerSourceByte
			r.added = append(r.added, name)
		}
		return data, err
	})
	c.readers[key] = r
	return r
}

// agree reports whether the labels that f loads, as a file of pkg, give each path
// the package that the labels before them gave it.
func (r *sharedReader) agree(f *build.File, pkg string) bool {
	for _, stmt := range f.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok || load.Module == nil {
			continue
		}
		// The checks read the same labels: see labels.ParseRelative in warn.
		label := labels.ParseRelative(load.Module.Value, pkg)
		if label.Repository != "" || label.Target == "" {
			continue
		}
		path := label.Target
		if label.Package != "" {
			path = label.Package + "/" + label.Target
		}
		before, known := r.packages[path]
		if known && before != label.Package {
			return false
		}
		if !known {
			r.packages[path] = label.Package
			r.cache.size += entryBytes
		}
	}
	return true
}

// agreeOnNew is agree for the files that were parsed since the last call.
func (r *sharedReader) agreeOnNew() bool {
	added := r.added
	r.added = nil
	for _, path := range added {
		// Without a package, the label is the path. The reader has the file.
		if tree := r.GetFile("", path); tree != nil && !r.agree(tree, tree.Pkg) {
			return false
		}
	}
	return true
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
