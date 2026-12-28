package tester

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/source"
)

// defaultPollInterval is how often dependencies are checked for changes.
const defaultPollInterval = 500 * time.Millisecond

const watchQueueLimit = 1024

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

	// watchMu serializes backend watch changes without blocking the event drain.
	watchMu  sync.Mutex
	queueMu  sync.Mutex
	pending  map[string]fsnotify.Op
	overflow bool
	wake     chan struct{}
	workers  sync.WaitGroup

	// fsWatcher is the underlying file watcher.
	fsWatcher *fsnotify.Watcher

	// testFiles is the set of test files being watched.
	testFiles  map[string]bool
	testStates map[string]fileState
	watchIDs   map[string]watchIdentity

	// dependencies maps a file to the files that depend on it (reverse deps).
	// If "helper.star" is loaded by "test_foo.star", then dependencies["helper.star"] contains "test_foo.star"
	dependencies map[string]map[string]bool

	// loads maps a test file to the files it loads (forward deps).
	loads map[string][]string

	// gone remembers test files that disappeared, so that an atomic save
	// (remove or rename, then create) re-adds the file instead of losing it.
	gone map[string]bool

	// parsed remembers the load() modules of each file as it was when read, so
	// that tests which share a library do not each parse it. The paths are spelled
	// as in dependencies, which is how changes are reported.
	parsed map[string]parsedLoads

	// polled holds the last observed state of each dependency. Paths are
	// dropped once nothing depends on them.
	polled map[string]fileState

	// preludes are absolute paths of files executed before every test, so
	// every test depends on them.
	preludes []string

	// loadOpts resolves load labels as the runner does.
	loadOpts LoadOptions

	// discoverPaths, discoverPatterns, and discoverRecursive remember the
	// command-line discovery roots so newly created test files are added and run.
	discoverPaths     []string
	discoverPatterns  []string
	discoverRecursive bool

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

// parsedLoads are the modules that a file loaded in the given state.
type parsedLoads struct {
	state   fileState
	modules []string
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

type watchIdentity struct {
	file os.FileInfo
	dir  os.FileInfo
}

func sameWatchIdentity(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b)
}

func statWatchIdentity(p string) watchIdentity {
	file, _ := os.Stat(p)
	dir, _ := os.Stat(filepath.Dir(p))
	return watchIdentity{file: file, dir: dir}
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
		testStates:   make(map[string]fileState),
		watchIDs:     make(map[string]watchIdentity),
		dependencies: make(map[string]map[string]bool),
		loads:        make(map[string][]string),
		gone:         make(map[string]bool),
		polled:       make(map[string]fileState),
		parsed:       make(map[string]parsedLoads),
		pollInterval: pollInterval,
		rootDir:      rootDir,
		Events:       make(chan WatchEvent, 100),
		Errors:       make(chan error, 10),
		done:         make(chan struct{}),
		pending:      make(map[string]fsnotify.Op),
		wake:         make(chan struct{}, 1),
	}

	w.workers.Add(2)
	go w.drain()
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
	w.watchMu.Lock()
	defer w.watchMu.Unlock()

	absPath, err := filepath.Abs(testFile)
	if err != nil {
		return fmt.Errorf("getting absolute path: %w", err)
	}

	// Already watching this file
	if w.isTestFile(absPath) {
		return nil
	}

	// Watch the test file
	if err := w.watchTestFile(absPath); err != nil {
		return fmt.Errorf("watching %s: %w", absPath, err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.testFiles[absPath] = true
	w.testStates[absPath] = statState(absPath)
	w.watchIDs[absPath] = statWatchIdentity(absPath)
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
	paths := newLoadPaths(w.loadOpts, testFile)

	// conftest.star files are loaded implicitly by every test below them, so
	// edits (or creation) must rerun the test even without a load().
	for _, c := range append(w.conftestCandidates(testFile), w.preludes...) {
		w.recordDep(c, testFile)
		if deps, err := w.loadsOf(c, func() ([]byte, error) { return os.ReadFile(c) }); err == nil {
			w.trackModules(deps, c, c, testFile, paths, map[string]bool{testFile: true})
		}
	}

	deps, err := w.loadsOf(testFile, func() ([]byte, error) { return os.ReadFile(testFile) })
	if err != nil {
		return err
	}
	w.loads[testFile] = deps
	w.trackModules(deps, testFile, testFile, testFile, paths, map[string]bool{testFile: true})
	return nil
}

// conftestCandidates uses the runner's boundaries, including missing files.
func (w *Watcher) conftestCandidates(testFile string) []string {
	return conftestCandidates(testFile, w.rootDir)
}

// recordDep records depPath, which need not exist, as a dependency of testFile.
func (w *Watcher) recordDep(depPath, testFile string) {
	if w.dependencies[depPath] == nil {
		w.dependencies[depPath] = make(map[string]bool)
	}
	w.dependencies[depPath][testFile] = true
	w.pollDep(depPath)
}

// trackModules records the modules that file loads, and their loads in turn.
// real is the path the runner loads file from; they differ below a symlink.
// visited (keyed by path) guards against load cycles.
func (w *Watcher) trackModules(modules []string, file, real, testFile string, paths *loadPaths, visited map[string]bool) {
	for _, module := range modules {
		target, err := paths.locate(real, module)
		if err != nil {
			continue
		}
		// Keep the spelling of the watched files where it names the same file.
		if short, err := paths.locate(file, module); err == nil && sameResolved(short, target) {
			target = short
		}
		realTarget, within, err := paths.confine(real, module, target)
		if err != nil && !paths.mayBecome(real, module, target) {
			continue
		}
		// A missing or refused file is tracked too: creating or replacing it
		// later triggers a rerun.
		w.recordDep(target, testFile)
		if err != nil || visited[target] {
			continue
		}
		visited[target] = true
		read := func() ([]byte, error) {
			src, _, err := readModule(realTarget, within)
			return src, err
		}
		if deps, err := w.loadsOf(target, read); err == nil {
			w.trackModules(deps, target, realTarget, testFile, paths, visited)
		}
	}
}

// sameResolved reports whether two paths name one directory entry.
func sameResolved(a, b string) bool {
	if a == b {
		return true
	}
	dirA, errA := filepath.EvalSymlinks(filepath.Dir(a))
	dirB, errB := filepath.EvalSymlinks(filepath.Dir(b))
	return errA == nil && errB == nil && dirA == dirB && filepath.Base(a) == filepath.Base(b)
}

// loadsOf returns the modules that path loads. It reads and parses the file only
// if that changed since the last time. Caller must hold w.mu.
func (w *Watcher) loadsOf(path string, read func() ([]byte, error)) ([]string, error) {
	state := statState(path) // before the read, so that a change during it is noticed
	if parsed, ok := w.parsed[path]; ok && state.exists && parsed.state == state {
		return parsed.modules, nil
	}
	delete(w.parsed, path)
	src, err := read()
	if err != nil {
		return nil, err
	}
	modules, err := extractLoads(path, src)
	if err != nil {
		return nil, err
	}
	w.parsed[path] = parsedLoads{state, modules}
	return modules, nil
}

// extractLoads parses a Starlark file and returns its load() modules.
func extractLoads(file string, src []byte) ([]string, error) {
	f, err := syntax.Parse(file, source.WithoutBOM(src), 0)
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

// SetLoads records where load labels point, as the runner's options do. Like
// SetPreludes it may come before or after Add.
func (w *Watcher) SetLoads(opts LoadOptions) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loadOpts = opts
	for t := range w.testFiles {
		// Errors (unparsable tests) were reported when the test was added.
		_ = w.retrack(t)
	}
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

// SetDiscovery configures the path arguments used to discover new test files
// while watching. Directories among paths are also watched directly so newly
// created test files are noticed promptly.
func (w *Watcher) SetDiscovery(paths, patterns []string, recursive bool) {
	w.mu.Lock()
	w.discoverPaths = append([]string(nil), paths...)
	w.discoverPatterns = append([]string(nil), patterns...)
	w.discoverRecursive = recursive
	w.mu.Unlock()

	w.watchMu.Lock()
	defer w.watchMu.Unlock()
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			if abs, err := filepath.Abs(p); err == nil {
				_ = w.fsWatcher.Add(abs)
			}
		}
	}
}

// discoverNewTests re-runs discovery over the configured roots, adds any newly
// created test files to the watcher, and emits a Create event for them.
func (w *Watcher) discoverNewTests() {
	w.mu.RLock()
	if len(w.discoverPaths) == 0 {
		w.mu.RUnlock()
		return
	}
	paths := append([]string(nil), w.discoverPaths...)
	patterns := append([]string(nil), w.discoverPatterns...)
	recursive := w.discoverRecursive
	w.mu.RUnlock()

	found, err := ExpandPaths(paths, patterns, recursive)
	if err != nil {
		return
	}
	var added []string
	for _, p := range found {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if w.isTestFile(abs) {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := w.Add(abs); err != nil {
			w.sendErr(err)
			continue
		}
		added = append(added, abs)
	}
	if len(added) == 0 {
		return
	}
	sort.Strings(added)
	select {
	case w.Events <- WatchEvent{File: added[0], Op: fsnotify.Create, AffectedTests: added}:
	case <-w.done:
	}
}

// Remove removes a test file from watching.
func (w *Watcher) Remove(testFile string) error {
	w.watchMu.Lock()
	defer w.watchMu.Unlock()
	absPath, err := filepath.Abs(testFile)
	if err != nil {
		return err
	}
	w.mu.Lock()
	delete(w.testFiles, absPath)
	delete(w.testStates, absPath)
	delete(w.watchIDs, absPath)
	delete(w.gone, absPath)
	for dep := range w.dependencies {
		delete(w.dependencies[dep], absPath)
	}
	delete(w.loads, absPath)
	delete(w.parsed, absPath)
	w.mu.Unlock()
	return w.fsWatcher.Remove(absPath)
}

// Close stops the watcher and releases resources.
func (w *Watcher) Close() error {
	var err error
	w.closeOnce.Do(func() {
		close(w.done)
		// Windows Add checks closed before sending an unbuffered request to
		// the backend. Exclude an in-flight request while closing the backend.
		w.watchMu.Lock()
		err = w.fsWatcher.Close()
		w.watchMu.Unlock()
		w.workers.Wait()
	})
	return err
}

// enqueue never waits for the processor or takes the watcher state lock. If
// too many distinct paths arrive, a full rescan replaces the dropped detail.
func (w *Watcher) enqueue(event fsnotify.Event) {
	w.queueMu.Lock()
	if _, exists := w.pending[event.Name]; exists || len(w.pending) < watchQueueLimit {
		w.pending[event.Name] |= event.Op
	} else {
		w.overflow = true
	}
	w.queueMu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Watcher) takePending() (map[string]fsnotify.Op, bool) {
	w.queueMu.Lock()
	defer w.queueMu.Unlock()
	pending, overflow := w.pending, w.overflow
	w.pending = make(map[string]fsnotify.Op)
	w.overflow = false
	return pending, overflow
}

// drain remains active until the backend closes, including while Close waits
// for a backend operation that needs its event channel drained.
func (w *Watcher) drain() {
	defer w.workers.Done()
	events, errs := w.fsWatcher.Events, w.fsWatcher.Errors
	for events != nil || errs != nil {
		select {
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			w.enqueue(event)
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			w.sendErr(err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				w.queueMu.Lock()
				w.overflow = true
				w.queueMu.Unlock()
				select {
				case w.wake <- struct{}{}:
				default:
				}
			}
		}
	}
}

// run processes coalesced filesystem events and polls dependencies.
func (w *Watcher) run() {
	defer w.workers.Done()
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	var scan scanner
	for {
		select {
		case <-w.done:
			return
		case <-ticker.C:
			w.poll()
			scan.tick(time.Now, w.discoverNewTests)
			w.rearmTests(false)
		case <-w.wake:
			pending, overflow := w.takePending()
			needDiscover := overflow
			for name, op := range pending {
				if op&(fsnotify.Create|fsnotify.Rename) != 0 {
					if abs, err := filepath.Abs(name); err == nil && !w.isTestFile(abs) {
						needDiscover = true
					}
				}
				w.process(fsnotify.Event{Name: name, Op: op})
			}
			if needDiscover {
				w.discoverNewTests()
			}
			if overflow {
				w.rearmTests(true)
			}
		}
	}
}

// scanner spaces out the scans for new tests of an idle watcher.
type scanner struct {
	next time.Time
}

// tick calls scan unless it is too early for another one.
func (s *scanner) tick(now func() time.Time, scan func()) {
	start := now()
	if start.Before(s.next) {
		return
	}
	scan()
	end := now()
	s.next = end.Add(scanPause(end.Sub(start)))
}

// scanPause returns how long to wait after a scan for new tests that took the
// given time. Scans then take about 2% of the time, or more if one takes longer
// than 200 ms. New tests beside existing ones are found by events, without this
// delay.
func scanPause(took time.Duration) time.Duration {
	return min(50*took, 10*time.Second)
}

// rearmTests recovers missed events and watches directories recreated after
// deletion. Overflow causes every existing watched test to be rerun.
func (w *Watcher) rearmTests(overflow bool) {
	w.mu.RLock()
	files := make(map[string]bool, len(w.testFiles)+len(w.gone))
	states := make(map[string]fileState, len(w.testStates))
	identities := make(map[string]watchIdentity, len(w.watchIDs))
	for p := range w.testFiles {
		files[p] = true
		states[p] = w.testStates[p]
		identities[p] = w.watchIDs[p]
	}
	for p := range w.gone {
		files[p] = false
	}
	w.mu.RUnlock()
	watching := make(map[string]bool)
	for _, path := range w.fsWatcher.WatchList() {
		watching[filepath.Clean(path)] = true
	}
	isWatching := func(path string) bool {
		if watching[filepath.Clean(path)] {
			return true
		}
		// Some backends expose a symlink's resolved spelling.
		resolved, err := filepath.EvalSymlinks(path)
		return err == nil && watching[filepath.Clean(resolved)]
	}
	for p, watched := range files {
		state := statState(p)
		if !state.exists {
			if watched {
				w.process(fsnotify.Event{Name: p, Op: fsnotify.Remove})
			}
			continue
		}
		if !watched {
			if err := w.Add(p); err != nil {
				w.sendErr(err)
				continue
			}
			w.handleEvent(fsnotify.Event{Name: p, Op: fsnotify.Create})
		} else {
			w.mu.Lock()
			if w.testFiles[p] && w.testStates[p] == states[p] {
				w.testStates[p] = state
			}
			w.mu.Unlock()
			identity := statWatchIdentity(p)
			previous := identities[p]
			if overflow || !sameWatchIdentity(identity.file, previous.file) || !sameWatchIdentity(identity.dir, previous.dir) || !isWatching(p) || !isWatching(filepath.Dir(p)) {
				w.watchMu.Lock()
				if !w.isTestFile(p) {
					w.watchMu.Unlock()
					continue
				}
				err := w.watchTestFile(p)
				w.watchMu.Unlock()
				if err != nil {
					w.sendErr(err)
				} else {
					w.mu.Lock()
					if w.testFiles[p] {
						w.watchIDs[p] = identity
					}
					w.mu.Unlock()
				}
			}
			if overflow || state != states[p] {
				w.handleEvent(fsnotify.Event{Name: p, Op: fsnotify.Write})
			}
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
			delete(w.parsed, p)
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
				w.watchMu.Lock()
				_ = w.fsWatcher.Add(abs)
				w.watchMu.Unlock()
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
	// The event already schedules this version for a rerun. Advance the
	// polling baseline so the next tick does not report the same change.
	// A later edit is still reported by its event or a subsequent state change.
	w.mu.Lock()
	if w.testFiles[abs] {
		if state := statState(abs); state.exists {
			w.testStates[abs] = state
		}
	}
	w.mu.Unlock()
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
	delete(w.testStates, abs)
	delete(w.watchIDs, abs)
	delete(w.loads, abs)
	delete(w.parsed, abs)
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

// RefreshDependencies re-parses files and updates the dependency graph.
// A file may be a watched test file or a helper loaded by one; in the
// latter case every test depending on it is re-tracked, once however many of
// the files it depends on.
func (w *Watcher) RefreshDependencies(files ...string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	var firstErr error
	tests := map[string]bool{}
	for _, file := range files {
		absPath, err := filepath.Abs(file)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		delete(w.parsed, absPath) // timestamps can be too coarse to show the change
		if w.testFiles[absPath] {
			tests[absPath] = true
		}
		for t := range w.dependencies[absPath] {
			tests[t] = true
		}
	}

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
