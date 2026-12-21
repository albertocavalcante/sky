// Package tester provides file watching support for test runs.
package tester

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"go.starlark.net/syntax"
)

// defaultPollInterval is how often dependencies are checked for changes.
const defaultPollInterval = 500 * time.Millisecond

// Watcher watches test files and their dependencies for changes.
//
// Test files (and the directories that contain them, so that atomic saves and
// re-creations are seen) are watched with fsnotify, as before dependency
// tracking existed. Every dependency, that is a load() target, a conftest.star
// candidate or a prelude, existing or not, is stat-polled every pollInterval
// instead, wherever it lives, and fsnotify events about it are ignored so that
// no change is reported twice.
//
// Watching the dependencies' directories would be simpler, but fsnotify's
// kqueue backend (macOS, BSD) opens one descriptor per entry of every watched
// directory and rescans the whole directory on every change in it, so the cost
// would grow with the size of each ancestor directory (a repository root
// included). Its per-file watches can also stay on a replaced file after an
// atomic save, after which edits go unseen until restart. Polling keeps the
// descriptor cost independent of dependencies and detects their changes the
// same way on every platform, at the price of up to pollInterval of latency.
type Watcher struct {
	mu sync.RWMutex

	// fsWatcher is the underlying file watcher.
	fsWatcher *fsnotify.Watcher

	// testFiles is the set of test files being watched.
	testFiles map[string]bool

	// dependencies maps a file to the files that depend on it (reverse deps).
	// If "helper.star" is loaded by "test_foo.star", then dependencies["helper.star"] contains "test_foo.star"
	dependencies map[string]map[string]bool

	// loads maps a test file to the files it loads (forward deps).
	loads map[string][]string

	// gone remembers test files that disappeared, so that an atomic save
	// (remove or rename, then create) re-adds the file instead of losing it.
	gone map[string]bool

	// polled holds the last observed state of each dependency. Paths are
	// dropped once nothing depends on them.
	polled map[string]fileState

	// preludes are absolute paths of files executed before every test, so
	// every test depends on them.
	preludes []string

	// pollInterval is how often polled paths are checked.
	pollInterval time.Duration

	// rootDir is the root directory for resolving relative paths.
	rootDir string

	// Events channel receives file change notifications.
	Events chan WatchEvent

	// Errors channel receives watcher errors.
	Errors chan error

	// done signals the watcher to stop.
	done chan struct{}

	closeOnce sync.Once
}

// WatchEvent represents a file change event.
type WatchEvent struct {
	// File is the file that changed.
	File string

	// Op is the operation (write, create, remove, etc.).
	Op fsnotify.Op

	// AffectedTests lists test files affected by this change.
	// If the changed file is a test file itself, it will be in this list.
	// If the changed file is a dependency, all test files that load it will be listed.
	AffectedTests []string
}

// fileState is what polling compares to notice a change. It follows
// symlinks, as loading the file does.
type fileState struct {
	exists  bool
	size    int64
	modTime int64 // UnixNano
	// ino and ctime (UnixNano) come from the platform's stat data where
	// available (zero otherwise). They catch a replaced file and a same-size
	// edit that kept or restored its mtime.
	ino   uint64
	ctime int64
}

func statState(p string) fileState {
	fi, err := os.Stat(p)
	if err != nil {
		return fileState{}
	}
	ino, ctime := sysStat(fi)
	return fileState{exists: true, size: fi.Size(), modTime: fi.ModTime().UnixNano(), ino: ino, ctime: ctime}
}

// NewWatcher creates a new file watcher.
func NewWatcher(rootDir string) (*Watcher, error) {
	return newWatcher(rootDir, defaultPollInterval)
}

func newWatcher(rootDir string, pollInterval time.Duration) (*Watcher, error) {
	fsWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("creating watcher: %w", err)
	}

	w := &Watcher{
		fsWatcher:    fsWatcher,
		testFiles:    make(map[string]bool),
		dependencies: make(map[string]map[string]bool),
		loads:        make(map[string][]string),
		gone:         make(map[string]bool),
		polled:       make(map[string]fileState),
		pollInterval: pollInterval,
		rootDir:      rootDir,
		Events:       make(chan WatchEvent, 100),
		Errors:       make(chan error, 10),
		done:         make(chan struct{}),
	}

	go w.run()

	return w, nil
}

// sendErr delivers an error without ever blocking the caller.
func (w *Watcher) sendErr(err error) {
	select {
	case w.Errors <- err:
	default:
	}
}

// watchTestFile watches a test file and its parent directory (so atomic
// saves that replace the file via rename are still observed).
func (w *Watcher) watchTestFile(p string) error {
	if err := w.fsWatcher.Add(p); err != nil {
		return err
	}
	_ = w.fsWatcher.Add(filepath.Dir(p))
	return nil
}

// pollDep starts polling dep (which need not exist) unless it already is.
// Caller must hold w.mu.
func (w *Watcher) pollDep(dep string) {
	if _, ok := w.polled[dep]; !ok {
		w.polled[dep] = statState(dep)
	}
}

// Add adds a test file to watch, along with its dependencies.
func (w *Watcher) Add(testFile string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	absPath, err := filepath.Abs(testFile)
	if err != nil {
		return fmt.Errorf("getting absolute path: %w", err)
	}

	// Already watching this file
	if w.testFiles[absPath] {
		return nil
	}

	// Watch the test file
	if err := w.watchTestFile(absPath); err != nil {
		return fmt.Errorf("watching %s: %w", absPath, err)
	}
	w.testFiles[absPath] = true
	delete(w.gone, absPath)

	if err := w.trackTest(absPath); err != nil {
		// Report but don't fail - the file might have syntax errors
		w.sendErr(fmt.Errorf("extracting loads from %s: %w", absPath, err))
	}
	return nil
}

// trackTest parses testFile and records its direct and transitive deps.
// Caller must hold w.mu.
func (w *Watcher) trackTest(testFile string) error {
	// conftest.star files are loaded implicitly by every test below them, so
	// edits (or creation) must rerun the test even without a load().
	for _, c := range w.conftestCandidates(testFile) {
		w.trackDep(c, testFile, map[string]bool{testFile: true})
	}
	for _, p := range w.preludes {
		w.trackDep(p, testFile, map[string]bool{testFile: true})
	}

	deps, err := w.extractLoads(testFile)
	if err != nil {
		return err
	}
	w.loads[testFile] = deps

	visited := map[string]bool{testFile: true}
	for _, dep := range deps {
		depPath := w.resolveLoadPath(testFile, dep)
		if depPath == "" {
			continue
		}
		w.trackDep(depPath, testFile, visited)
	}
	return nil
}

// conftestCandidates lists the conftest.star paths (existing or not) that the
// runner may load for testFile: its directory and each ancestor up to rootDir.
// A test outside rootDir only considers its own directory.
func (w *Watcher) conftestCandidates(testFile string) []string {
	dir := filepath.Dir(testFile)
	root, err := filepath.Abs(w.rootDir)
	if err != nil {
		root = dir
	}
	if rel, err := filepath.Rel(root, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		root = dir
	}

	var out []string
	for {
		out = append(out, filepath.Join(dir, "conftest.star"))
		parent := filepath.Dir(dir)
		if dir == root || parent == dir {
			return out
		}
		dir = parent
	}
}

// trackDep records depPath as a dependency of testFile and recurses into its
// loads. visited (keyed by absolute path) guards against load cycles.
func (w *Watcher) trackDep(depPath, testFile string, visited map[string]bool) {
	if w.dependencies[depPath] == nil {
		w.dependencies[depPath] = make(map[string]bool)
	}
	w.dependencies[depPath][testFile] = true
	w.pollDep(depPath)

	if visited[depPath] {
		return
	}
	visited[depPath] = true

	deps, err := w.extractLoads(depPath)
	if err != nil {
		return
	}
	for _, dep := range deps {
		p := w.resolveLoadPath(depPath, dep)
		if p == "" {
			continue
		}
		w.trackDep(p, testFile, visited)
	}
}

// extractLoads parses a Starlark file and returns its load() modules.
func (w *Watcher) extractLoads(file string) ([]string, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	f, err := syntax.Parse(file, src, 0)
	if err != nil {
		return nil, err
	}

	var loads []string
	for _, stmt := range f.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			// Get the module path (first argument to load())
			if module, ok := load.Module.Value.(string); ok {
				loads = append(loads, module)
			}
		}
	}

	return loads, nil
}

// resolveLoadPath resolves a load path relative to the loading file.
func (w *Watcher) resolveLoadPath(fromFile, loadPath string) string {
	// Skip Bazel-style absolute labels (//pkg:file or @repo//pkg:file)
	if strings.HasPrefix(loadPath, "//") || strings.HasPrefix(loadPath, "@") {
		return ""
	}

	// Resolve relative to the loading file's directory
	dir := filepath.Dir(fromFile)
	resolved := filepath.Join(dir, loadPath)

	// The file need not exist yet: it is still tracked so that creating it
	// later triggers a rerun.
	absPath, err := filepath.Abs(resolved)
	if err != nil {
		return ""
	}
	return absPath
}

// SetPreludes records files that run before every test (--prelude and the
// config's prelude list), so that editing one reruns every test. Relative
// paths resolve against the working directory, as the runner reads them.
// It may come before or after Add; a later call replaces the earlier set.
func (w *Watcher) SetPreludes(paths []string) error {
	abs := make([]string, 0, len(paths))
	for _, p := range paths {
		a, err := filepath.Abs(p)
		if err != nil {
			return fmt.Errorf("resolving prelude %s: %w", p, err)
		}
		abs = append(abs, a)
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.preludes = abs
	for t := range w.testFiles {
		// Errors (unparsable tests) were reported when the test was added.
		_ = w.retrack(t)
	}
	return nil
}

// Remove removes a test file from watching.
func (w *Watcher) Remove(testFile string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	absPath, err := filepath.Abs(testFile)
	if err != nil {
		return err
	}

	delete(w.testFiles, absPath)

	// Remove from deps tracking
	for dep := range w.dependencies {
		delete(w.dependencies[dep], absPath)
	}

	delete(w.loads, absPath)

	return w.fsWatcher.Remove(absPath)
}

// Close stops the watcher and releases resources.
func (w *Watcher) Close() error {
	var err error
	w.closeOnce.Do(func() {
		close(w.done)
		err = w.fsWatcher.Close()
	})
	return err
}

// run processes filesystem events and polls dependencies.
func (w *Watcher) run() {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return

		case <-ticker.C:
			w.poll()

		case event, ok := <-w.fsWatcher.Events:
			if !ok {
				return
			}

			w.process(event)

		case err, ok := <-w.fsWatcher.Errors:
			if !ok {
				return
			}
			w.sendErr(err)
		}
	}
}

// poll reports changes to the polled dependencies.
func (w *Watcher) poll() {
	for _, ev := range w.pollChanges() {
		w.handleEvent(ev)
	}
}

// pollChanges stats every polled path and returns an event for each one
// whose state changed since the last look. The paths are stat-ed without
// holding the lock.
func (w *Watcher) pollChanges() []fsnotify.Event {
	w.mu.Lock()
	snapshot := make(map[string]fileState, len(w.polled))
	for p, st := range w.polled {
		if len(w.dependencies[p]) == 0 {
			delete(w.polled, p)
			continue
		}
		snapshot[p] = st
	}
	w.mu.Unlock()
	if len(snapshot) == 0 {
		return nil
	}

	current := make(map[string]fileState, len(snapshot))
	for p := range snapshot {
		current[p] = statState(p)
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	var events []fsnotify.Event
	for p, before := range snapshot {
		now := current[p]
		// Skip a path dropped or re-seeded while we were not holding the
		// lock: its stored state is no longer what we compared against.
		if st, ok := w.polled[p]; !ok || st != before || now == before {
			continue
		}
		if w.testFiles[p] {
			// Preserve the last polled state until the fsnotify removal has
			// removed the test from the watched set. Otherwise a poll that
			// wins the race hides the deletion from dependent tests.
			continue
		}
		w.polled[p] = now
		op := fsnotify.Write
		switch {
		case !before.exists:
			op = fsnotify.Create
		case !now.exists:
			op = fsnotify.Remove
		}
		events = append(events, fsnotify.Event{Name: p, Op: op})
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Name < events[j].Name })
	return events
}

// process applies one filesystem event to the watched set. Only events about
// test files (current or recently deleted) count: dependencies are polled,
// and other files in a test directory do not matter.
func (w *Watcher) process(event fsnotify.Event) {
	abs, err := filepath.Abs(event.Name)
	if err != nil {
		w.sendErr(fmt.Errorf("resolve absolute path for event %s: %w", event.Name, err))
		return
	}
	if !w.isTestFile(abs) && !w.wasGone(abs) {
		return
	}
	if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		_, err := os.Stat(abs)
		switch {
		case err == nil:
			// Atomic saves replace the inode; re-arm the explicit watch of
			// the test file. Nothing else is ever added explicitly, so a
			// file merely renamed over in a watched directory is left alone.
			if w.isTestFile(abs) {
				_ = w.fsWatcher.Add(abs)
			}
		case errors.Is(err, fs.ErrNotExist):
			// Really gone: the test file leaves the watched set. Tests that
			// load it are told by polling, which tracks it as a dependency.
			w.forgetTest(abs)
			return
		}
	}
	if event.Op&(fsnotify.Write|fsnotify.Create) == 0 {
		return
	}
	if event.Op&fsnotify.Create != 0 && w.wasGone(abs) {
		_ = w.Add(abs)
	}
	w.handleEvent(event)
}

func (w *Watcher) isTestFile(abs string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.testFiles[abs]
}

// forgetTest drops a deleted test file from the watched set.
func (w *Watcher) forgetTest(abs string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.testFiles[abs] {
		return
	}
	delete(w.testFiles, abs)
	delete(w.loads, abs)
	for _, set := range w.dependencies {
		delete(set, abs)
	}
	w.gone[abs] = true
}

func (w *Watcher) wasGone(abs string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.gone[abs]
}

// handleEvent processes a file change event.
func (w *Watcher) handleEvent(event fsnotify.Event) {
	absPath, err := filepath.Abs(event.Name)
	if err != nil {
		w.sendErr(fmt.Errorf("resolve absolute path for event %s: %w", event.Name, err))
		return
	}

	// Collect under the lock, but send after releasing it: a consumer that
	// calls RefreshDependencies (write lock) must never wait on a producer
	// that is itself blocked sending to the consumer.
	affected := w.collectAffected(absPath)
	if len(affected) > 0 {
		select {
		case w.Events <- WatchEvent{File: absPath, Op: event.Op, AffectedTests: affected}:
		case <-w.done:
		}
	}
}

// collectAffected returns the test files affected by a change to absPath.
func (w *Watcher) collectAffected(absPath string) []string {
	w.mu.RLock()
	defer w.mu.RUnlock()

	var affected []string

	// If it's a test file itself, it's affected
	if w.testFiles[absPath] {
		affected = append(affected, absPath)
	}

	// Find all test files that depend on this file
	if deps, ok := w.dependencies[absPath]; ok {
		for testFile := range deps {
			// Avoid duplicates
			found := false
			for _, a := range affected {
				if a == testFile {
					found = true
					break
				}
			}
			if !found {
				affected = append(affected, testFile)
			}
		}
	}

	return affected
}

// WatchedFiles returns the list of files being watched.
func (w *Watcher) WatchedFiles() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()

	var files []string
	for f := range w.testFiles {
		files = append(files, f)
	}
	return files
}

// AffectedTestFiles returns all test files affected by changes to the given file.
func (w *Watcher) AffectedTestFiles(file string) []string {
	w.mu.RLock()
	defer w.mu.RUnlock()

	absPath, err := filepath.Abs(file)
	if err != nil {
		w.sendErr(fmt.Errorf("resolve absolute path for %s: %w", file, err))
		return nil
	}

	var affected []string

	// If it's a test file itself
	if w.testFiles[absPath] {
		affected = append(affected, absPath)
	}

	// All test files that depend on this file
	if deps, ok := w.dependencies[absPath]; ok {
		for testFile := range deps {
			found := false
			for _, a := range affected {
				if a == testFile {
					found = true
					break
				}
			}
			if !found {
				affected = append(affected, testFile)
			}
		}
	}

	return affected
}

// RefreshDependencies re-parses a file and updates the dependency graph.
// The file may be a watched test file or a helper loaded by one; in the
// latter case every test depending on it is re-tracked.
func (w *Watcher) RefreshDependencies(file string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	absPath, err := filepath.Abs(file)
	if err != nil {
		return err
	}

	tests := map[string]bool{}
	if w.testFiles[absPath] {
		tests[absPath] = true
	}
	for t := range w.dependencies[absPath] {
		tests[t] = true
	}

	var firstErr error
	for t := range tests {
		if err := w.retrack(t); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// retrack forgets and re-records the dependencies of test file t.
// Caller must hold w.mu.
func (w *Watcher) retrack(t string) error {
	for _, set := range w.dependencies {
		delete(set, t)
	}
	delete(w.loads, t)
	return w.trackTest(t)
}
