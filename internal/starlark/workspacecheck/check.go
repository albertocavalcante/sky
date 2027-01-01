package workspacecheck

import (
	"maps"
	"os"
)

// check is one run of CheckFile. It looks at each file on disk once, however often
// a rule asks for it, and compares what the Checker has cached with that.
type check struct {
	*Checker
	files  map[string]fileState    // each path as this check first saw it
	bzl    map[string]*bzlFileInfo // each library this check has looked up
	inputs fileStates              // of the cache entry being built, or nil
}

// fileState tells whether a path still has the content it had before.
type fileState struct {
	info   os.FileInfo // nil if there is no such file on disk
	exists bool        // as a regular file on disk or for Options.FileExists
}

func (s fileState) same(other fileState) bool {
	a, b := s.info, other.info
	if a == nil || b == nil {
		return a == nil && b == nil && s.exists == other.exists
	}
	return s.exists == other.exists && os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// fileStates are the files that a cache entry was made from, by path, as they were
// just before they were used. They include files that were looked for in vain.
type fileStates map[string]fileState

func (s fileStates) same(other fileStates) bool {
	return maps.EqualFunc(s, other, fileState.same)
}

func (c *Checker) newCheck() *check {
	return &check{Checker: c, files: make(map[string]fileState), bzl: make(map[string]*bzlFileInfo)}
}

// stat must not be called with mu held, because FileExists can take other locks.
func (c *Checker) stat(path string) fileState {
	info, err := os.Stat(path)
	if err != nil {
		info = nil
	}
	exists := info != nil && info.Mode().IsRegular() || c.isOverlay != nil && c.isOverlay(path)
	return fileState{info, exists}
}

func (c *check) file(path string) fileState {
	state, ok := c.files[path]
	if !ok {
		state = c.stat(path)
		c.files[path] = state
	}
	if c.inputs != nil {
		c.inputs[path] = state
	}
	return state
}

func (c *check) fileExists(path string) bool {
	return c.file(path).exists
}

func (c *check) readFile(path string) ([]byte, error) {
	c.file(path) // before the read, so that a change during it is noticed
	return c.read(path)
}

// FileExists implements bazelworkspace.FS while recording file states for
// cache invalidation.
func (c *check) FileExists(path string) bool { return c.fileExists(path) }

// ReadFile implements bazelworkspace.FS while recording file states for
// cache invalidation.
func (c *check) ReadFile(path string) ([]byte, error) { return c.readFile(path) }

// record calls build and returns the files it used, or nil if they do not matter.
func (c *check) record(build func()) fileStates {
	if !c.assumeUnchanged {
		c.inputs = make(fileStates)
	}
	build()
	inputs := c.inputs
	c.inputs = nil
	return inputs
}

// upToDate reports whether a cache entry made from inputs still applies.
func (c *check) upToDate(inputs fileStates) bool {
	for path, state := range inputs {
		if !state.same(c.file(path)) {
			return false
		}
	}
	return true
}

// settled reports whether inputs did not change while an entry was made from them.
// Otherwise the entry may hold new content under an old state. It looks at the disk
// again, unlike upToDate.
func (c *check) settled(inputs fileStates) bool {
	for path, state := range inputs {
		if !state.same(c.stat(path)) {
			return false
		}
	}
	return true
}
