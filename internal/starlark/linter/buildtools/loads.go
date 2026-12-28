package buildtools

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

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
	readFile  func(string) ([]byte, error)
	readState func(string) ([]byte, linter.FileState, error) // or nil
	state     func(string) linter.FileState                  // or nil
	root      string
	cache     *loadCache
	call      *loadRun
	limit     int64
}

// loadsOf returns nil if the rules may not read files.
func loadsOf(pass *linter.Pass) *loads {
	if pass.ReadFile == nil {
		return nil
	}
	return &loads{
		readFile:  pass.ReadFile,
		readState: pass.ReadState,
		state:     pass.FileState,
		root:      pass.ReadRoot,
		cache:     linter.Kept(pass, newLoadCache),
		call:      linter.RunShared(pass, newLoadRun),
		limit:     pass.LoadCacheBytes,
	}
}

type multiFileCheck func(*build.File, *warn.FileReader) []*warn.LinterFinding

// run runs check on f with the files of the set. The result is the same as with a
// new reader.
func (l *loads) run(f *build.File, set fileSet, check multiFileCheck) []*warn.LinterFinding {
	return l.runShared(f, set, check, func(f *build.File, r *sharedReader) []*warn.LinterFinding {
		return check(f, r.FileReader)
	})
}

// runShared is run with a check that can use what the shared reader knows. Its
// result must be that of check, which runs without one.
func (l *loads) runShared(f *build.File, set fileSet, check multiFileCheck, shared func(*build.File, *sharedReader) []*warn.LinterFinding) []*warn.LinterFinding {
	// Another call is using the cache. Waiting would add its reads to the time of
	// this one, which may also have been canceled, so check without the cache.
	if !l.cache.mu.TryLock() {
		return l.uncached(f, set, check)
	}
	l.cache.readState, l.cache.state = l.readState, l.state
	key := readerKey{l.root, set}
	done := false
	defer func() {
		// Nothing has verified the reader of a check that panics.
		if !done {
			l.cache.drop(key)
		}
		l.cache.release(l.limit)
	}()
	reader := l.cache.reader(key, f, l.call, l.readFile, l.limit)
	agreed := reader.agree(f, f.Pkg)
	findings := shared(f, reader)
	added := reader.agreeOnNew()
	// The new files can lead to ones that the reader already had.
	done = agreed && added.agreed && (set != allFiles || l.cache.fresh(key, reader, added.trees...))
	if done {
		return findings
	}
	// The check may have used a tree of an older content, or one that has the
	// package of another label. Run it again, and start again for the next file.
	l.cache.drop(key)
	return l.uncached(f, set, check)
}

// uncached runs check on f with a reader of its own.
func (l *loads) uncached(f *build.File, set fileSet, check multiFileCheck) []*warn.LinterFinding {
	return check(f, warn.NewFileReader(func(name string) ([]byte, error) {
		return set.read(name, l.readFile)
	}))
}

// loadCache keeps the parsed loaded files of a driver, from one call to the next:
// an editor makes a call for each change of a buffer. Many files load the same
// ones. No check changes a loaded file; TestLoadedTreesStayUnchanged watches that.
//
// A tree from an earlier call is used again only if its file still has the content
// that was parsed. So a call looks once at each kept file that the linted file can
// reach. It reads the file again, through its own reader, unless the state of the
// file shows that it did not change since the last read.
type loadCache struct {
	mu        sync.Mutex // held by the check that uses the cache
	readers   map[readerKey]*sharedReader
	run       *loadRun                                       // of the check that runs now
	readFile  func(string) ([]byte, error)                   // of the file that is linted now
	readState func(string) ([]byte, linter.FileState, error) // instead of readFile, or nil
	state     func(string) linter.FileState                  // like readFile, or nil
	size      int64                                          // about the memory of the readers
}

type readerKey struct {
	root string
	set  fileSet
}

func newLoadCache() *loadCache {
	return &loadCache{readers: make(map[readerKey]*sharedReader)}
}

// loadRun is what one call of the driver has seen of the files.
type loadRun struct {
	id   uint64
	seen map[loadedName]stamp
}

var loadRuns atomic.Uint64

func newLoadRun() *loadRun {
	return &loadRun{id: loadRuns.Add(1), seen: make(map[loadedName]stamp)}
}

type loadedName struct{ root, name string }

// stamp tells whether a file reads as it did before.
type stamp struct {
	sum    [sha256.Size]byte
	failed bool             // it cannot be read, for example because it does not exist
	state  linter.FileState // of the file that was read, or unknown
}

// same reports whether the file reads the same, whatever its state is.
func (s stamp) same(other stamp) bool {
	return s.sum == other.sum && s.failed == other.failed
}

func stampOf(data []byte, err error) stamp {
	if err != nil {
		return stamp{failed: true}
	}
	return stamp{sum: sha256.Sum256(data)}
}

// read reads the file at path for the linted file.
func (c *loadCache) read(path string) ([]byte, stamp, error) {
	stats.reads.Add(1)
	if c.readState == nil {
		data, err := c.readFile(path)
		return data, stampOf(data, err), err
	}
	data, state, err := c.readState(path)
	now := stampOf(data, err)
	now.state = state
	return data, now, err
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
	sources  map[string]stamp  // of each file that the reader asked for
	only     uint64            // the run that read all the sources, or 0 if several did
	parsed   int               // counts the reads of the sources
	walker   uint64            // the run that walked last, and what it saw
	walkedAt int
	walked   map[string]bool
	macros   map[loadedSymbol]bool // whether each is a rule or macro, see knownMacros
	size     int64                 // its part of the size of the cache
}

func (r *sharedReader) grow(n int64) {
	r.size += n
	r.cache.size += n
}

// reader returns the reader for the check of f. A warn.FileReader cannot forget a
// single file, so it starts again if a file that f can reach changed, and a cache
// over the limit starts again as a whole. Files are linted directory by directory,
// so the files that the next ones load are soon back. One check can exceed the
// limit by the files that it loads itself.
func (c *loadCache) reader(key readerKey, f *build.File, run *loadRun, readFile func(string) ([]byte, error), limit int64) *sharedReader {
	c.run, c.readFile = run, readFile
	if c.size >= limit {
		c.reset()
	}
	if r := c.readers[key]; r != nil {
		if c.fresh(key, r, f) {
			return r
		}
		c.drop(key)
	}
	r := &sharedReader{cache: c, packages: make(map[string]string), sources: make(map[string]stamp), only: run.id}
	r.FileReader = warn.NewFileReader(func(name string) ([]byte, error) {
		data, err := key.set.read(name, func(name string) ([]byte, error) {
			stats.looks.Add(1)
			data, now, err := c.read(name)
			r.sources[name] = now
			r.parsed++
			if r.only != c.run.id {
				r.only = 0
			}
			c.run.seen[loadedName{key.root, name}] = now
			return data, err
		})
		r.grow(entryBytes)
		if err == nil {
			stats.loads.Add(1)
			r.grow(int64(len(data)) * treeBytesPerSourceByte)
			r.added = append(r.added, name)
		}
		return data, err
	})
	c.readers[key] = r
	return r
}

// fresh reports whether each tree that r holds and that the loads of from lead to
// is the file as this run reads it. The checks follow only load statements, and
// only the checks that see all files follow those of a loaded file.
//
// It reads no file that r does not hold: the checks open files as they need them.
func (c *loadCache) fresh(key readerKey, r *sharedReader, from ...*build.File) bool {
	if r.only == c.run.id {
		return true
	}
	// Many linted files of a run lead to the same files.
	if r.walker != c.run.id || r.walkedAt != r.parsed {
		r.walker, r.walkedAt, r.walked = c.run.id, r.parsed, make(map[string]bool)
	}
	trees := slices.Clone(from)
	for i := 0; i < len(trees); i++ {
		for _, label := range loadedLabels(trees[i], trees[i].Pkg) {
			path := labelPath(label)
			was, held := r.sources[path]
			if !held || r.walked[path] {
				continue
			}
			now := c.look(key.root, path, was)
			if !now.same(was) {
				return false
			}
			r.sources[path] = now
			r.walked[path] = true
			if tree := r.GetFile(label.Package, label.Target); tree != nil && key.set == allFiles {
				trees = append(trees, tree)
			}
		}
	}
	return true
}

// look returns the stamp that the file at path has now. A run looks at a file
// once, however many rules and linted files ask.
func (c *loadCache) look(root, path string, was stamp) stamp {
	key := loadedName{root, path}
	if now, ok := c.run.seen[key]; ok {
		return now
	}
	stats.looks.Add(1)
	now := was
	if c.state == nil || !was.state.Known() || c.state(path) != was.state {
		_, now, _ = c.read(path)
	}
	c.run.seen[key] = now
	return now
}

func (c *loadCache) drop(key readerKey) {
	if r := c.readers[key]; r != nil {
		c.size -= r.size
		delete(c.readers, key)
	}
}

func (c *loadCache) reset() {
	clear(c.readers)
	c.size = 0
}

// release ends a check. The reader of the file belongs to one call of the driver,
// so the cache must not hold on to it.
func (c *loadCache) release(limit int64) {
	if limit <= 0 {
		c.reset()
	}
	c.run, c.readFile, c.readState, c.state = nil, nil, nil, nil
	c.mu.Unlock()
}

// agree reports whether the labels that f loads, as a file of pkg, give each path
// the package that the labels before them gave it.
func (r *sharedReader) agree(f *build.File, pkg string) bool {
	for _, label := range loadedLabels(f, pkg) {
		path := labelPath(label)
		before, known := r.packages[path]
		if known && before != label.Package {
			return false
		}
		if !known {
			r.packages[path] = label.Package
			r.grow(entryBytes)
		}
	}
	return true
}

// loadedLabels returns the labels of the files that the checks read for the loads
// of f, as a file of pkg: see labels.ParseRelative in warn.
func loadedLabels(f *build.File, pkg string) []labels.Label {
	var found []labels.Label
	for _, stmt := range f.Stmt {
		if load, ok := stmt.(*build.LoadStmt); ok {
			if label, ok := loadedLabel(load, pkg); ok {
				found = append(found, label)
			}
		}
	}
	return found
}

func loadedLabel(load *build.LoadStmt, pkg string) (labels.Label, bool) {
	if load.Module == nil {
		return labels.Label{}, false
	}
	label := labels.ParseRelative(load.Module.Value, pkg)
	return label, label.Repository == "" && label.Target != ""
}

// labelPath is the path that a warn.FileReader reads for label.
func labelPath(label labels.Label) string {
	if label.Package == "" {
		return label.Target
	}
	return label.Package + "/" + label.Target
}

// newFiles are the files that a check added to a reader.
type newFiles struct {
	trees  []*build.File
	agreed bool // see sharedReader.agree
}

// agreeOnNew is agree for the files that were parsed since the last call.
func (r *sharedReader) agreeOnNew() newFiles {
	found := newFiles{agreed: true}
	for _, path := range r.added {
		// Without a package, the label is the path. The reader has the file.
		if tree := r.GetFile("", path); tree != nil {
			found.trees = append(found.trees, tree)
			found.agreed = found.agreed && r.agree(tree, tree.Pkg)
		}
	}
	r.added = nil
	return found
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
