package lsp

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// A config comes with the source tree, so an editor reads it before anyone has
// looked at it. It can only select rules and dialects, and a Starlark config is not
// run. The size limit and the check for a regular file keep a hostile one from
// blocking the server, and skyconfig limits how deeply TOML is nested.
const maxConfigBytes = 256 << 10

// maxConfigProblem bounds the error text shown to the user, in runes.
const maxConfigProblem = 500

// configCache holds what the server makes of each config file in use.
type configCache[T any] struct {
	defaults T
	find     func(dir string) (lintconfig.Source, error)
	load     func(lintconfig.Source) (T, error)
	// describe returns the message for a config that cannot be used, or "" for
	// none. The path is empty when find failed, and kept says whether an earlier
	// valid content still applies.
	describe func(path string, err error, kept bool) string
	// doubt marks a value that applies although a config cannot be used, or is nil.
	doubt func(T) T

	mu       sync.Mutex                // not held while a config is read
	revision uint64                    // incremented by forget
	files    map[string]*configFile[T] // by config path
	selected map[string]string         // the config path last found, by directory
	known    map[string]bool           // the directories looked up since forget
	problems map[string]string         // the current problem, by config path or directory
}

type configFile[T any] struct {
	mu      sync.Mutex
	info    os.FileInfo // identifies the content that was read last
	problem string      // of that content
	err     error       // why that content cannot be used, told or not
	inputs  fileStates  // of the files that the content names
	valid   bool        // whether value is set
	value   T           // from the last valid content
}

// inUse returns what applies for the content of file, whose lock is held.
func (d *configCache[T]) inUse(file *configFile[T]) T {
	value := d.defaults
	if file.valid {
		value = file.value
	}
	if file.err != nil {
		value = d.doubted(value)
	}
	return value
}

func (d *configCache[T]) doubted(value T) T {
	if d.doubt == nil {
		return value
	}
	return d.doubt(value)
}

func newConfigCache[T any](defaults T, find func(string) (lintconfig.Source, error), load func(lintconfig.Source) (T, error), describe func(string, error, bool) string) *configCache[T] {
	return &configCache[T]{
		defaults: defaults, find: find, load: load, describe: describe,
		files: make(map[string]*configFile[T]), selected: make(map[string]string), known: make(map[string]bool), problems: make(map[string]string),
	}
}

// forDir returns the value of the config for dir, or the default one. The config
// is looked up on every call, which costs a few stat calls, and read again only
// when it changed. While it is invalid, its last valid content applies, or else the
// default. A problem is returned the first time it is seen.
func (d *configCache[T]) forDir(dir string) (value T, problem string) {
	found := d.lookup(dir)
	if found.problem == "" {
		d.resolve(found.key)
		return found.value, ""
	}
	return found.value, d.note(found.key, found.problem)
}

// stored is forDir without a new look at the disk for a directory that was looked
// up since the last call of forget. It leaves a problem for forDir to tell.
func (d *configCache[T]) stored(dir string) T {
	d.mu.Lock()
	known, path := d.known[dir], d.selected[dir]
	file := d.files[path]
	d.mu.Unlock()
	if known && path == "" {
		return d.defaults
	}
	if known && file != nil {
		file.mu.Lock()
		value, valid := d.inUse(file), file.valid
		file.mu.Unlock()
		if valid {
			return value
		}
	}
	return d.lookup(dir).value
}

// forget makes stored look every directory up again.
func (d *configCache[T]) forget() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.revision++
	clear(d.known)
}

// configLookup is what a config means for a directory.
type configLookup[T any] struct {
	value   T
	key     string // the path of the config, or the directory
	problem string // for the user, or ""
	err     error  // set if there is a config, but no valid content of it so far
}

func (d *configCache[T]) lookup(dir string) configLookup[T] {
	none := configLookup[T]{value: d.defaults, key: dir}
	if !filepath.IsAbs(dir) {
		return none // an unsaved document
	}
	source, file, err := d.findFile(dir)
	if err != nil {
		none.value, none.problem, none.err = d.doubted(d.defaults), d.describe("", err, false), err
		return none
	}
	if file == nil {
		return none
	}
	file.mu.Lock()
	defer file.mu.Unlock()
	info, err := os.Stat(source.Path)
	if err != nil || !sameFileState(file.info, info) || file.inputs.changed() {
		file.info, file.problem = info, ""
		var value T
		value, err = d.loadChecked(source, info, err)
		file.err = err
		file.inputs = nil
		if with, ok := any(value).(interface{ readFiles() fileStates }); ok && err == nil {
			file.inputs = with.readFiles()
		} else if with := (*inputError)(nil); errors.As(err, &with) {
			file.inputs = with.inputs
		}
		if err == nil {
			file.value, file.valid = value, true
		} else {
			file.problem = d.describe(source.Path, err, file.valid)
		}
	}
	found := configLookup[T]{value: d.inUse(file), key: source.Path, problem: file.problem}
	if !file.valid {
		found.err = file.err
	}
	return found
}

// findFile keeps a slow directory search from undoing a later forget.
// Search without the lock, but verify the revision and record the selection
// together. If a change arrived during discovery, search again.
func (d *configCache[T]) findFile(dir string) (lintconfig.Source, *configFile[T], error) {
	for {
		d.mu.Lock()
		revision := d.revision
		d.mu.Unlock()

		source, err := d.find(dir)

		d.mu.Lock()
		if revision != d.revision {
			d.mu.Unlock()
			continue
		}
		var file *configFile[T]
		if err == nil {
			file = d.selectFileLocked(dir, source.Path)
		}
		d.mu.Unlock()
		return source, file, err
	}
}

// selectFileLocked records which config dir uses and returns its entry, or
// nil for no config. A previously selected file that is gone is forgotten.
func (d *configCache[T]) selectFileLocked(dir, path string) *configFile[T] {
	d.resolveLocked(dir)
	d.known[dir] = true
	if old := d.selected[dir]; old != path {
		if _, err := os.Stat(old); old != "" && errors.Is(err, os.ErrNotExist) {
			delete(d.files, old)
			d.resolveLocked(old)
		}
		d.selected[dir] = path
	}
	if path == "" {
		return nil
	}
	if d.files[path] == nil {
		d.files[path] = &configFile[T]{}
	}
	return d.files[path]
}

func (d *configCache[T]) loadChecked(source lintconfig.Source, info os.FileInfo, err error) (none T, _ error) {
	switch {
	case err != nil:
		return none, err
	case !info.Mode().IsRegular():
		return none, fmt.Errorf("not a regular file")
	case info.Size() > maxConfigBytes:
		return none, fmt.Errorf("too large (limit %d bytes)", maxConfigBytes)
	}
	return d.load(source)
}

// note records a problem and returns it unless it is already known, also from
// another directory.
func (d *configCache[T]) note(key, problem string) string {
	if r := []rune(problem); len(r) > maxConfigProblem {
		problem = string(r[:maxConfigProblem]) + "..."
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	known := false
	for _, other := range d.problems {
		known = known || other == problem
	}
	d.problems[key] = problem
	if known {
		return ""
	}
	return problem
}

// resolve forgets the problem of key, also where other directories share it, so
// that it is told again if it comes back.
func (d *configCache[T]) resolve(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resolveLocked(key)
}

func (d *configCache[T]) resolveLocked(key string) {
	if problem, ok := d.problems[key]; ok {
		maps.DeleteFunc(d.problems, func(_, other string) bool { return other == problem })
	}
}

func sameFileState(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// fileStates are the files that a config names, as they were just before they were
// read, by path. A missing file has no state.
type fileStates map[string]os.FileInfo

func statFiles(paths []string) fileStates {
	states := make(fileStates, len(paths))
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			info = nil
		}
		states[path] = info
	}
	return states
}

func (f fileStates) changed() bool {
	for path, old := range f {
		info, err := os.Stat(path)
		if err != nil && old == nil {
			continue
		}
		if err != nil || !sameFileState(old, info) {
			return true
		}
	}
	return false
}

// inputError is a problem that a change of one of the files can solve.
type inputError struct {
	error
	inputs fileStates
	kinds  *choice.Classifier // what is known without the names, or nil
}

// formats reports whether enough is known to format files all the same.
func (e *inputError) formats() bool { return e.kinds != nil && !e.kinds.Unread() }

func (e *inputError) Unwrap() error { return e.error }
