package tester

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// newDepsWatcher writes files into dir and returns a watcher on dir whose
// polling only runs when a test calls w.poll().
func newDepsWatcher(t *testing.T, dir string, files map[string]string) *Watcher {
	t.Helper()
	for name, body := range files {
		writeFile(t, filepath.Join(dir, name), body)
	}
	w, err := newWatcher(dir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func recvEvent(t *testing.T, w *Watcher) WatchEvent {
	t.Helper()
	select {
	case ev := <-w.Events:
		return ev
	case <-time.After(10 * time.Second): // hang guard only
		t.Fatal("no event")
		return WatchEvent{}
	}
}

// expectQuiet fails if any event arrives within d.
func expectQuiet(t *testing.T, w *Watcher, d time.Duration) {
	t.Helper()
	select {
	case ev := <-w.Events:
		t.Errorf("unexpected event %+v", ev)
	case <-time.After(d):
	}
}

// drainQuiet discards events until none has arrived for d, so that a
// leftover from an earlier step cannot stand in for the next one.
func drainQuiet(t *testing.T, w *Watcher, d time.Duration) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		quiet := time.NewTimer(d)
		select {
		case <-w.Events:
			quiet.Stop()
		case <-quiet.C:
			return
		case <-deadline.C:
			quiet.Stop()
			t.Fatal("watch events did not become quiet within 10 seconds")
		}
	}
}

func TestWatcher_ConftestEditAffectsTest(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"conftest.star": "x = 1\n", "test_a.star": "def test_a():\n  pass\n"})
	tf := filepath.Join(dir, "test_a.star")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "conftest.star")
	if got := w.AffectedTestFiles(conf); len(got) != 1 || got[0] != tf {
		t.Fatalf("AffectedTestFiles(conftest) = %v, want [%s]", got, tf)
	}
	writeFile(t, conf, "x = 22\n")
	w.poll()
	if ev := recvEvent(t, w); ev.File != conf || !sameSet(ev.AffectedTests, []string{tf}) {
		t.Errorf("event = %+v", ev)
	}
}

func TestWatcher_ConftestCreatedLater(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"test_a.star": "x = 1\n"})
	tf := filepath.Join(dir, "test_a.star")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "conftest.star")
	writeFile(t, conf, "y = 1\n")
	w.poll()
	if ev := recvEvent(t, w); ev.File != conf || ev.Op != fsnotify.Create || !sameSet(ev.AffectedTests, []string{tf}) {
		t.Errorf("event = %+v", ev)
	}
}

func TestWatcher_ConftestDeletedAndRecreated(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"conftest.star": "x = 1\n", "test_a.star": "x = 1\n"})
	tf := filepath.Join(dir, "test_a.star")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "conftest.star")
	if err := os.Remove(conf); err != nil {
		t.Fatal(err)
	}
	w.poll()
	if ev := waitFor(t, w, conf, tf); ev.Op != fsnotify.Remove {
		t.Errorf("deletion event = %+v", ev)
	}
	writeFile(t, conf, "x = 2\n")
	w.poll()
	if ev := waitFor(t, w, conf, tf); ev.Op != fsnotify.Create {
		t.Errorf("recreation event = %+v", ev)
	}
}

func TestWatcher_QueueCoalescesAndSignalsOverflow(t *testing.T) {
	w := &Watcher{pending: make(map[string]fsnotify.Op), wake: make(chan struct{}, 1)}
	w.enqueue(fsnotify.Event{Name: "first", Op: fsnotify.Write})
	w.enqueue(fsnotify.Event{Name: "first", Op: fsnotify.Remove})
	for i := 1; i < watchQueueLimit; i++ {
		w.enqueue(fsnotify.Event{Name: fmt.Sprint(i), Op: fsnotify.Create})
	}
	w.enqueue(fsnotify.Event{Name: "overflow", Op: fsnotify.Create})
	pending, overflow := w.takePending()
	if !overflow || len(pending) != watchQueueLimit || pending["first"] != fsnotify.Write|fsnotify.Remove {
		t.Fatalf("pending entries = %d, first = %v, overflow = %v", len(pending), pending["first"], overflow)
	}
	if pending, overflow = w.takePending(); overflow || len(pending) != 0 {
		t.Fatalf("queue did not reset: %v, overflow = %v", pending, overflow)
	}
}

func TestWatcher_RearmRecreatedDirectory(t *testing.T) {
	dir := t.TempDir()
	testDir := filepath.Join(dir, "tests")
	if err := os.Mkdir(testDir, 0o755); err != nil {
		t.Fatal(err)
	}
	w := newDepsWatcher(t, dir, map[string]string{"tests/test_a.star": "x = 1\n"})
	tf := filepath.Join(testDir, "test_a.star")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(testDir); err != nil {
		t.Fatal(err)
	}
	w.rearmTests(false)
	if err := os.Mkdir(testDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, tf, "x = 2\n")
	w.rearmTests(false)
	for {
		if ev := waitFor(t, w, tf, tf); ev.Op&fsnotify.Create != 0 {
			break
		}
	}
	if !w.isTestFile(tf) {
		t.Fatal("recreated test was not restored to the watched set")
	}
}

func TestWatcher_OverflowRerunsWatchedTests(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"test_a.star": "x = 1\n", "test_b.star": "x = 2\n"})
	a, b := filepath.Join(dir, "test_a.star"), filepath.Join(dir, "test_b.star")
	for _, file := range []string{a, b} {
		if err := w.Add(file); err != nil {
			t.Fatal(err)
		}
	}
	w.rearmTests(true)
	seen := map[string]bool{}
	for len(seen) < 2 {
		ev := recvEvent(t, w)
		if !sameSet(ev.AffectedTests, []string{ev.File}) {
			t.Fatalf("unexpected overflow event: %+v", ev)
		}
		seen[ev.File] = true
	}
	if !seen[a] || !seen[b] {
		t.Fatalf("overflow reran %v, want %s and %s", seen, a, b)
	}
}

func TestWatcher_RearmsMissingBackendWatches(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"test_a.star": "x = 1\n"})
	path := filepath.Join(dir, "test_a.star")
	if err := w.Add(path); err != nil {
		t.Fatal(err)
	}
	w.watchMu.Lock()
	err := w.fsWatcher.Remove(path)
	w.watchMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	w.rearmTests(false)
	found := false
	for _, watched := range w.fsWatcher.WatchList() {
		if filepath.Clean(watched) == filepath.Clean(path) {
			found = true
		}
	}
	if !found {
		t.Fatal("missing file watch was not restored")
	}
}

func TestSameWatchIdentity(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	writeFile(t, a, "a")
	writeFile(t, b, "b")
	first, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	again, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	if !sameWatchIdentity(first, again) || sameWatchIdentity(first, other) || sameWatchIdentity(first, nil) {
		t.Fatal("watch identity comparison missed same, changed, or missing file")
	}
}

func TestWatcher_EventUpdatesPolledTestState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test_a.star")
	writeFile(t, path, "x = 1\n")
	w := &Watcher{
		testFiles:    map[string]bool{path: true},
		testStates:   map[string]fileState{path: statState(path)},
		dependencies: make(map[string]map[string]bool),
		Events:       make(chan WatchEvent, 1),
		done:         make(chan struct{}),
	}
	writeFile(t, path, "x = 222\n")
	w.process(fsnotify.Event{Name: path, Op: fsnotify.Write})
	if got, want := w.testStates[path], statState(path); got != want {
		t.Fatalf("handled event left stale poll state: got %+v want %+v", got, want)
	}
	if ev := recvEvent(t, w); ev.File != path || ev.Op != fsnotify.Write {
		t.Fatalf("event = %+v", ev)
	}
}

func TestWatcher_CloseJoinsWorkers(t *testing.T) {
	w, err := newWatcher(t.TempDir(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- w.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not join watcher workers")
	}
}

func TestWatcher_MissingLoadCreatedLater(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"test_a.star": "load(\"later.star\", \"v\")\n"})
	tf := filepath.Join(dir, "test_a.star")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(dir, "later.star")
	if got := w.AffectedTestFiles(later); len(got) != 1 || got[0] != tf {
		t.Fatalf("AffectedTestFiles(later) = %v, want [%s]", got, tf)
	}
	// The new file's own loads become tracked after the refresh.
	writeFile(t, later, "load(\"deeper.star\", \"d\")\nv = 1\n")
	w.poll()
	if ev := recvEvent(t, w); ev.File != later {
		t.Errorf("event = %+v", ev)
	}
	if err := w.RefreshDependencies(later); err != nil {
		t.Fatal(err)
	}
	if got := w.AffectedTestFiles(filepath.Join(dir, "deeper.star")); len(got) != 1 || got[0] != tf {
		t.Errorf("deeper not tracked: %v", got)
	}
}

func TestWatcher_DeletedTestFileLeavesWatchedSet(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"test_a.star": "x = 1\n", "test_b.star": "x = 1\n"})
	a, b := filepath.Join(dir, "test_a.star"), filepath.Join(dir, "test_b.star")
	for _, f := range []string{a, b} {
		if err := w.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	w.process(fsnotify.Event{Name: a, Op: fsnotify.Remove})
	if got := w.WatchedFiles(); len(got) != 1 || got[0] != b {
		t.Fatalf("WatchedFiles = %v, want [%s]", got, b)
	}
	expectQuiet(t, w, 200*time.Millisecond)
	// Re-created (e.g. the tail of an atomic save): watched again.
	writeFile(t, a, "x = 2\n")
	w.process(fsnotify.Event{Name: a, Op: fsnotify.Create})
	if ev := recvEvent(t, w); len(ev.AffectedTests) != 1 || ev.AffectedTests[0] != a {
		t.Errorf("event = %+v", ev)
	}
	if len(w.WatchedFiles()) != 2 {
		t.Errorf("WatchedFiles = %v, want both", w.WatchedFiles())
	}
}

func TestWatcher_DeletedDependencyRerunsAndIsRecreatable(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"h.star": "x = 1\n", "test_a.star": "load(\"h.star\", \"x\")\n"})
	tf, h := filepath.Join(dir, "test_a.star"), filepath.Join(dir, "h.star")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(h); err != nil {
		t.Fatal(err)
	}
	w.poll()
	if ev := recvEvent(t, w); ev.File != h || ev.Op != fsnotify.Remove || !sameSet(ev.AffectedTests, []string{tf}) {
		t.Errorf("event = %+v", ev)
	}
	if err := w.RefreshDependencies(h); err != nil {
		t.Fatal(err)
	}
	if got := w.AffectedTestFiles(h); len(got) != 1 {
		t.Errorf("deleted dep no longer tracked: %v", got)
	}
	writeFile(t, h, "x = 2\n")
	w.poll()
	if ev := recvEvent(t, w); ev.File != h || ev.Op != fsnotify.Create {
		t.Errorf("event = %+v", ev)
	}
}

// A dependency in a test directory is reported by polling only: fsnotify
// events about it are ignored, so one change never reruns tests twice.
func TestWatcher_FsnotifyEventsForDependenciesIgnored(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"h.star": "x = 1\n", "test_a.star": "load(\"h.star\", \"x\")\n"})
	tf, h := filepath.Join(dir, "test_a.star"), filepath.Join(dir, "h.star")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	for _, op := range []fsnotify.Op{fsnotify.Write, fsnotify.Create, fsnotify.Remove, fsnotify.Rename} {
		w.process(fsnotify.Event{Name: h, Op: op})
	}
	expectQuiet(t, w, 200*time.Millisecond)
}

// Polling must notice a file replaced by one of the same size and mtime (an
// mtime-preserving copy), which size and mtime alone cannot.
func TestWatcher_PollSeesMtimePreservingReplace(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("inode and ctime are only compared on darwin and linux")
	}
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"h.star": "x = 1\n", "test_a.star": "load(\"h.star\", \"x\")\n"})
	tf, h := filepath.Join(dir, "test_a.star"), filepath.Join(dir, "h.star")
	fi, err := os.Stat(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "h.tmp")
	writeFile(t, tmp, "x = 2\n")
	if err := os.Chtimes(tmp, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, h); err != nil {
		t.Fatal(err)
	}
	if evs := w.pollChanges(); len(evs) != 1 || evs[0].Name != h || evs[0].Op != fsnotify.Write {
		t.Errorf("pollChanges = %v, want one WRITE for %s", evs, h)
	}
}

// A dependency reached through a symlink is polled through the link, so
// editing the target reruns the test.
func TestWatcher_SymlinkedDependency(t *testing.T) {
	root := t.TempDir()
	pkg, lib := filepath.Join(root, "pkg"), filepath.Join(root, "lib")
	for _, d := range []string{pkg, lib} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target, link := filepath.Join(lib, "real.star"), filepath.Join(pkg, "h.star")
	writeFile(t, target, "x = 1\n")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	tf := filepath.Join(pkg, "test_a.star")
	writeFile(t, tf, "load(\"h.star\", \"x\")\n")
	w := newDepsWatcher(t, root, nil)
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	writeFile(t, target, "x = 22\n")
	w.poll()
	if ev := recvEvent(t, w); ev.File != link || !sameSet(ev.AffectedTests, []string{tf}) {
		t.Errorf("event = %+v", ev)
	}
	atomicSave(t, target, "x = 333\n")
	w.poll()
	if ev := recvEvent(t, w); ev.File != link {
		t.Errorf("event = %+v", ev)
	}
}

// waitFor reads events until one is about file and affects exactly want.
// Unrelated events (an editor's temporary file, a duplicate) are skipped.
func waitFor(t *testing.T, w *Watcher, file string, want ...string) WatchEvent {
	t.Helper()
	timeout := time.After(10 * time.Second) // hang guard only
	for {
		select {
		case ev := <-w.Events:
			if ev.File != file {
				continue
			}
			if !sameSet(ev.AffectedTests, want) {
				t.Fatalf("event for %s affects %v, want %v", file, ev.AffectedTests, want)
			}
			return ev
		case <-timeout:
			t.Fatalf("no event for %s", file)
			return WatchEvent{}
		}
	}
}

func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]bool{}
	for _, g := range got {
		seen[g] = true
	}
	for _, x := range want {
		if !seen[x] {
			return false
		}
	}
	return true
}

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// atomicSave replaces p the way many editors do: write a temporary file in
// the same directory, then rename it over p.
func atomicSave(t *testing.T, p, body string) {
	t.Helper()
	tmp := filepath.Join(filepath.Dir(p), ".tmp-"+filepath.Base(p))
	writeFile(t, tmp, body)
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
}

// openFDs counts this process's open descriptors, or returns -1 where the
// platform offers no cheap way to list them.
func openFDs() int {
	if runtime.GOOS == "windows" {
		return -1
	}
	for _, d := range []string{"/dev/fd", "/proc/self/fd"} {
		if ents, err := os.ReadDir(d); err == nil {
			return len(ents)
		}
	}
	return -1
}

// A test below a large directory must not watch that directory: with
// kqueue (macOS) each watched directory costs one descriptor per entry. Its
// conftest.star, preludes and load() targets there are polled instead.
func TestWatcher_AncestorDirsCostNoDescriptors(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 300; i++ {
		writeFile(t, filepath.Join(root, fmt.Sprintf("f%03d.txt", i)), "")
	}
	pkg := filepath.Join(root, "pkg")
	if err := os.Mkdir(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	conf, prelude := filepath.Join(root, "conftest.star"), filepath.Join(root, "prelude.star")
	helper, missing := filepath.Join(root, "helper.star"), filepath.Join(root, "missing.star")
	writeFile(t, conf, "c = 1\n")
	writeFile(t, prelude, "p = 1\n")
	writeFile(t, helper, "h = 1\n")
	tf := filepath.Join(pkg, "test_a.star")
	writeFile(t, tf, "load(\"../helper.star\", \"h\")\nload(\"../missing.star\", \"m\")\n")

	w, err := newWatcher(root, time.Hour) // polled by hand below
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := w.SetPreludes([]string{prelude}); err != nil {
		t.Fatal(err)
	}

	before := openFDs()
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	after := openFDs()
	if before >= 0 && after-before > 20 {
		t.Errorf("Add opened %d descriptors with a 300-entry ancestor directory, want <= 20", after-before)
	}
	for _, p := range w.fsWatcher.WatchList() {
		if p != pkg && p != tf {
			t.Errorf("unexpected fsnotify watch %s (want only %s and %s)", p, pkg, tf)
		}
	}

	// Every dependency is still covered.
	writeFile(t, conf, "c = 22\n")
	writeFile(t, prelude, "p = 22\n")
	writeFile(t, helper, "h = 22\n")
	writeFile(t, missing, "m = 1\n")
	got := map[string]fsnotify.Op{}
	for _, ev := range w.pollChanges() {
		got[ev.Name] = ev.Op
	}
	want := map[string]fsnotify.Op{conf: fsnotify.Write, prelude: fsnotify.Write, helper: fsnotify.Write, missing: fsnotify.Create}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("polled changes = %v, want %v", got, want)
	}
	if evs := w.pollChanges(); len(evs) != 0 {
		t.Errorf("second poll reported %v, want nothing", evs)
	}
}

func TestWatcher_PreludeEditRerunsEveryTest(t *testing.T) {
	dir := t.TempDir()
	prelude := filepath.Join(dir, "helpers", "prelude.star")
	if err := os.Mkdir(filepath.Dir(prelude), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, prelude, "p = 1\n")
	a, b := filepath.Join(dir, "test_a.star"), filepath.Join(dir, "test_b.star")
	writeFile(t, a, "x = 1\n")
	writeFile(t, b, "x = 1\n")

	w, err := newWatcher(dir, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := w.Add(a); err != nil { // added before the preludes are known
		t.Fatal(err)
	}
	if err := w.SetPreludes([]string{prelude}); err != nil {
		t.Fatal(err)
	}
	if err := w.Add(b); err != nil {
		t.Fatal(err)
	}
	if got := w.AffectedTestFiles(prelude); !sameSet(got, []string{a, b}) {
		t.Fatalf("AffectedTestFiles(prelude) = %v, want [%s %s]", got, a, b)
	}
	writeFile(t, prelude, "p = 22\n")
	waitFor(t, w, prelude, a, b)

	// A second call replaces the first set.
	other := filepath.Join(dir, "helpers", "other.star")
	if err := w.SetPreludes([]string{other}); err != nil {
		t.Fatal(err)
	}
	if got := w.AffectedTestFiles(prelude); len(got) != 0 {
		t.Errorf("AffectedTestFiles(old prelude) = %v, want none", got)
	}
	if got := w.AffectedTestFiles(other); !sameSet(got, []string{a, b}) {
		t.Errorf("AffectedTestFiles(new prelude) = %v, want [%s %s]", got, a, b)
	}
}

// The tests below use real files and the real fsnotify and polling loops.
// They wait for the expected event (bounded by a hang guard) instead of
// sleeping, so slow machines only make them slower.

func TestWatcher_RealFS_AncestorConftestCreated(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	tf := filepath.Join(pkg, "test_a.star")
	writeFile(t, tf, "x = 1\n")
	w, err := newWatcher(root, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}

	conf := filepath.Join(root, "conftest.star")
	writeFile(t, conf, "c = 1\n")
	if ev := waitFor(t, w, conf, tf); ev.Op != fsnotify.Create {
		t.Errorf("op = %v, want CREATE", ev.Op)
	}
	atomicSave(t, conf, "c = 22\n")
	waitFor(t, w, conf, tf)

	// A conftest in the test's own directory is polled the same way.
	local := filepath.Join(pkg, "conftest.star")
	writeFile(t, local, "c = 1\n")
	waitFor(t, w, local, tf)
}

func TestWatcher_RealFS_DependencyDeletedAndRecreated(t *testing.T) {
	for _, tc := range []struct{ name, load string }{
		{"same directory", "h.star"},
		{"other directory", "../lib/h.star"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pkg, lib := filepath.Join(root, "pkg"), filepath.Join(root, "lib")
			for _, d := range []string{pkg, lib} {
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			tf := filepath.Join(pkg, "test_a.star")
			h := filepath.Clean(filepath.Join(pkg, tc.load))
			writeFile(t, h, "x = 1\n")
			writeFile(t, tf, fmt.Sprintf("load(%q, \"x\")\n", tc.load))
			w, err := newWatcher(root, 20*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = w.Close() })
			if err := w.Add(tf); err != nil {
				t.Fatal(err)
			}

			if err := os.Remove(h); err != nil {
				t.Fatal(err)
			}
			waitFor(t, w, h, tf)
			if err := w.RefreshDependencies(h); err != nil {
				t.Fatal(err)
			}
			writeFile(t, h, "x = 2\n")
			waitFor(t, w, h, tf)
			if err := w.RefreshDependencies(h); err != nil {
				t.Fatal(err)
			}
			// Each body has a new length, so that the change shows even
			// where mtimes are coarse.
			for _, body := range []string{"x = 30\n", "x = 400\n"} {
				drainQuiet(t, w, 100*time.Millisecond)
				atomicSave(t, h, body)
				waitFor(t, w, h, tf)
			}
			drainQuiet(t, w, 100*time.Millisecond)
			writeFile(t, h, "x = 5000\n") // in-place edit
			waitFor(t, w, h, tf)
		})
	}
}

// A file renamed over in a watched directory is re-watched only if it is a
// test file.
func TestWatcher_RenameRewatchesOnlyTestFiles(t *testing.T) {
	dir := t.TempDir()
	w := newDepsWatcher(t, dir, map[string]string{"test_a.star": "x = 1\n", "notes.txt": "n\n"})
	tf, other := filepath.Join(dir, "test_a.star"), filepath.Join(dir, "notes.txt")
	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	w.process(fsnotify.Event{Name: other, Op: fsnotify.Rename})
	for _, p := range w.fsWatcher.WatchList() {
		if p == other {
			t.Errorf("untracked %s was added to the watch list", other)
		}
	}
}

func TestPollDeletionOfTestDependencyInEitherOrder(t *testing.T) {
	for _, pollFirst := range []bool{true, false} {
		t.Run(fmt.Sprint("poll-first=", pollFirst), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test_dep.star")
			writeFile(t, path, "original")
			w := &Watcher{
				testFiles:    map[string]bool{path: true},
				dependencies: map[string]map[string]bool{path: {"dependent": true}},
				gone:         map[string]bool{},
				polled:       map[string]fileState{path: statState(path)},
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if pollFirst {
				if ev := w.pollChanges(); len(ev) != 0 {
					t.Fatalf("unexpected early event: %v", ev)
				}
			}
			w.forgetTest(path)
			ev := w.pollChanges()
			if len(ev) != 1 || ev[0].Name != path || ev[0].Op != fsnotify.Remove {
				t.Fatalf("deletion events: %v", ev)
			}
			writeFile(t, path, "replacement")
			ev = w.pollChanges()
			if len(ev) != 1 || ev[0].Name != path || ev[0].Op != fsnotify.Create {
				t.Fatalf("recreation events: %v", ev)
			}
		})
	}
}

func TestWatcherConftestCandidatesMatchRunnerBoundary(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "work")
	suite := filepath.Join(cwd, "pkg")
	if err := os.MkdirAll(suite, 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(root, "MODULE.bazel"), filepath.Join(root, "conftest.star"), filepath.Join(cwd, "conftest.star"), filepath.Join(suite, "conftest.star")} {
		writeFile(t, path, "")
	}
	t.Chdir(cwd)
	file := filepath.Join(suite, "test_a.star")
	got := (&Watcher{rootDir: cwd}).conftestCandidates(file)
	want := New(DefaultOptions()).findConftestFiles(file)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("watcher=%v runner=%v", got, want)
	}
}
