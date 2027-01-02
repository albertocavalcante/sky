package tester

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/google/go-cmp/cmp"
)

// AffectedTestFiles asks, for a path that may be relative, the function that
// the watcher calls on a file event.
func (w *Watcher) AffectedTestFiles(file string) []string {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil
	}
	return w.collectAffected(abs)
}

func TestWatcher_Basic(t *testing.T) {
	dir := t.TempDir()

	// Create a test file
	testFile := filepath.Join(dir, "test_basic.star")
	content := `def test_basic():
    assert.eq(1, 1)
`
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Create watcher
	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer func() { _ = watcher.Close() }()

	// Add test file
	if err := watcher.Add(testFile); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	// Verify file is being watched
	watched := watcher.WatchedFiles()
	if len(watched) != 1 {
		t.Errorf("expected 1 watched file, got %d", len(watched))
	}
}

func TestWatcher_WithLoads(t *testing.T) {
	dir := t.TempDir()

	// Create a helper file
	helperFile := filepath.Join(dir, "helpers.star")
	helperContent := `def helper():
    return 42
`
	if err := os.WriteFile(helperFile, []byte(helperContent), 0644); err != nil {
		t.Fatalf("failed to write helper file: %v", err)
	}

	// Create a test file that loads the helper
	testFile := filepath.Join(dir, "test_with_load.star")
	testContent := `load("helpers.star", "helper")

def test_with_helper():
    assert.eq(helper(), 42)
`
	if err := os.WriteFile(testFile, []byte(testContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Create watcher
	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer func() { _ = watcher.Close() }()

	// Add test file
	if err := watcher.Add(testFile); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	// Helper file change should affect the test file
	affected := watcher.AffectedTestFiles(helperFile)
	if len(affected) != 1 {
		t.Errorf("expected 1 affected test, got %d", len(affected))
	}

	absTestFile, _ := filepath.Abs(testFile)
	if len(affected) > 0 && affected[0] != absTestFile {
		t.Errorf("expected affected test %q, got %q", absTestFile, affected[0])
	}
}

func TestWatcher_TransitiveDeps(t *testing.T) {
	dir := t.TempDir()

	// Create base helper
	baseFile := filepath.Join(dir, "base.star")
	baseContent := `BASE_VALUE = 10
`
	if err := os.WriteFile(baseFile, []byte(baseContent), 0644); err != nil {
		t.Fatalf("failed to write base file: %v", err)
	}

	// Create helper that loads base
	helperFile := filepath.Join(dir, "helper.star")
	helperContent := `load("base.star", "BASE_VALUE")

def get_value():
    return BASE_VALUE * 2
`
	if err := os.WriteFile(helperFile, []byte(helperContent), 0644); err != nil {
		t.Fatalf("failed to write helper file: %v", err)
	}

	// Create test file that loads helper
	testFile := filepath.Join(dir, "test_transitive.star")
	testContent := `load("helper.star", "get_value")

def test_value():
    assert.eq(get_value(), 20)
`
	if err := os.WriteFile(testFile, []byte(testContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Create watcher
	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer func() { _ = watcher.Close() }()

	// Add test file
	if err := watcher.Add(testFile); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	// Base file change should affect the test file (transitive dependency)
	affected := watcher.AffectedTestFiles(baseFile)
	if len(affected) != 1 {
		t.Errorf("expected 1 affected test for base file, got %d", len(affected))
	}

	// Helper file change should also affect the test file
	affected = watcher.AffectedTestFiles(helperFile)
	if len(affected) != 1 {
		t.Errorf("expected 1 affected test for helper file, got %d", len(affected))
	}
}

func TestWatcher_FileChange(t *testing.T) {
	dir := t.TempDir()

	// Create a test file
	testFile := filepath.Join(dir, "test_change.star")
	content := `def test_change():
    assert.eq(1, 1)
`
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Create watcher
	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer func() { _ = watcher.Close() }()

	// Add test file
	if err := watcher.Add(testFile); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	// Modify the file
	newContent := `def test_change():
    assert.eq(2, 2)
`
	// Small delay to ensure watcher is set up
	time.Sleep(50 * time.Millisecond)

	if err := os.WriteFile(testFile, []byte(newContent), 0644); err != nil {
		t.Fatalf("failed to modify test file: %v", err)
	}

	// Wait for event with timeout
	select {
	case event := <-watcher.Events:
		absTestFile, _ := filepath.Abs(testFile)
		if event.File != absTestFile {
			t.Errorf("expected file %q, got %q", absTestFile, event.File)
		}
		if len(event.AffectedTests) != 1 {
			t.Errorf("expected 1 affected test, got %d", len(event.AffectedTests))
		}
	case <-time.After(2 * time.Second):
		t.Error("timeout waiting for file change event")
	}
}

func TestWatcher_Remove(t *testing.T) {
	dir := t.TempDir()

	// Create a test file
	testFile := filepath.Join(dir, "test_remove.star")
	content := `def test_remove():
    assert.eq(1, 1)
`
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Create watcher
	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer func() { _ = watcher.Close() }()

	// Add test file
	if err := watcher.Add(testFile); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	// Remove test file from watching
	if err := watcher.Remove(testFile); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}

	// Verify file is no longer being watched
	watched := watcher.WatchedFiles()
	if len(watched) != 0 {
		t.Errorf("expected 0 watched files after remove, got %d", len(watched))
	}
}

func TestWatcher_IgnoreBazelLabels(t *testing.T) {
	dir := t.TempDir()

	// Create a test file that uses Bazel-style labels (should be ignored)
	testFile := filepath.Join(dir, "test_bazel.star")
	testContent := `load("//pkg:helper.bzl", "helper")
load("@external//lib:utils.bzl", "util")

def test_bazel():
    pass
`
	if err := os.WriteFile(testFile, []byte(testContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Create watcher
	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer func() { _ = watcher.Close() }()

	// Add test file - should not fail even though load targets don't exist
	if err := watcher.Add(testFile); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	// Bazel-style loads should not be tracked as dependencies
	watched := watcher.WatchedFiles()
	if len(watched) != 1 {
		t.Errorf("expected only 1 watched file (the test file), got %d", len(watched))
	}
}

func TestWatcher_RefreshDependencies(t *testing.T) {
	dir := t.TempDir()

	// Create helper file
	helperFile := filepath.Join(dir, "helper.star")
	if err := os.WriteFile(helperFile, []byte(`HELPER_VALUE = 1`), 0644); err != nil {
		t.Fatalf("failed to write helper file: %v", err)
	}

	// Create another helper
	helper2File := filepath.Join(dir, "helper2.star")
	if err := os.WriteFile(helper2File, []byte(`HELPER2_VALUE = 2`), 0644); err != nil {
		t.Fatalf("failed to write helper2 file: %v", err)
	}

	// Create test file that loads only helper.star
	testFile := filepath.Join(dir, "test_refresh.star")
	content1 := `load("helper.star", "HELPER_VALUE")

def test_value():
    assert.eq(HELPER_VALUE, 1)
`
	if err := os.WriteFile(testFile, []byte(content1), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Create watcher
	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	defer func() { _ = watcher.Close() }()

	// Add test file
	if err := watcher.Add(testFile); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	// Initially, only helper.star should affect the test
	affected := watcher.AffectedTestFiles(helperFile)
	if len(affected) != 1 {
		t.Errorf("expected 1 affected test for helper.star, got %d", len(affected))
	}

	affected = watcher.AffectedTestFiles(helper2File)
	if len(affected) != 0 {
		t.Errorf("expected 0 affected tests for helper2.star, got %d", len(affected))
	}

	// Update test file to load helper2.star instead
	content2 := `load("helper2.star", "HELPER2_VALUE")

def test_value():
    assert.eq(HELPER2_VALUE, 2)
`
	if err := os.WriteFile(testFile, []byte(content2), 0644); err != nil {
		t.Fatalf("failed to modify test file: %v", err)
	}

	// Refresh dependencies
	if err := watcher.RefreshDependencies(testFile); err != nil {
		t.Fatalf("RefreshDependencies failed: %v", err)
	}

	// Now helper2.star should affect the test
	affected = watcher.AffectedTestFiles(helper2File)
	if len(affected) != 1 {
		t.Errorf("expected 1 affected test for helper2.star after refresh, got %d", len(affected))
	}
}

func TestWatcher_RefreshDependenciesOfSeveralFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old, added := write("old.star", "V = 1\n"), write("added.star", "V = 1\n")
	broken := write("a_test.star", "load(\"old.star\", \"V\")\n")
	good := write("b_test.star", "load(\"old.star\", \"V\")\n")

	watcher, err := NewWatcher(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watcher.Close() }()
	for _, file := range []string{broken, good} {
		if err := watcher.Add(file); err != nil {
			t.Fatal(err)
		}
	}

	write("a_test.star", "load(\n")
	write("b_test.star", "load(\"added.star\", \"V\")\n")
	if err := watcher.RefreshDependencies(broken, good); err == nil {
		t.Error("no error for the file that does not parse")
	}
	if got := watcher.AffectedTestFiles(added); len(got) != 1 || got[0] != good {
		t.Errorf("tests affected by added.star = %v, want %s", got, good)
	}
	if got := watcher.AffectedTestFiles(old); len(got) != 0 {
		t.Errorf("tests affected by old.star = %v, want none", got)
	}
}

func TestWatcher_LoadCycles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	a := write("a.star", `load("b.star", "y")
x = 1
`)
	b := write("b.star", `load("a.star", "x")
y = 1
`)
	self := write("self.star", `load("self.star", "z")
z = 1
`)

	w, err := NewWatcher(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	for _, f := range []string{a, self} {
		if err := w.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	if diff := cmp.Diff([]string{a}, w.AffectedTestFiles(b)); diff != "" {
		t.Errorf("AffectedTestFiles(b) mismatch (-want +got):\n%s", diff)
	}
}

func TestWatcher_CloseTwice(t *testing.T) {
	w, err := NewWatcher(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	_ = w.Close()
}

func TestWatcher_AddManyBadFilesDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWatcher(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	done := make(chan struct{})
	go func() {
		for i := range 30 {
			p := filepath.Join(dir, fmt.Sprintf("bad%d.star", i))
			_ = os.WriteFile(p, []byte("def ("), 0o644)
			_ = w.Add(p)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Add blocked on full Errors channel")
	}
}

func TestWatcher_RefreshDependencies_Helper(t *testing.T) {
	dir := t.TempDir()
	h := filepath.Join(dir, "h.star")
	h2 := filepath.Join(dir, "h2.star")
	tf := filepath.Join(dir, "test_x.star")

	files := map[string]string{
		h:  "x = 1\n",
		h2: "y = 1\n",
		tf: `load("h.star", "x")` + "\n",
	}
	for p, b := range files {
		if err := os.WriteFile(p, []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	w, err := NewWatcher(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}
	updatedHelper := `load("h2.star", "y")
x = 1
`
	if err := os.WriteFile(h, []byte(updatedHelper), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.RefreshDependencies(h); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{tf}, w.AffectedTestFiles(h2)); diff != "" {
		t.Errorf("AffectedTestFiles(h2) mismatch (-want +got):\n%s", diff)
	}
}

func TestWatcher_AtomicSave(t *testing.T) {
	dir := t.TempDir()
	tf := filepath.Join(dir, "test_x.star")
	if err := os.WriteFile(tf, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, err := NewWatcher(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	if err := w.Add(tf); err != nil {
		t.Fatal(err)
	}

	for i := range 2 {
		tmp := filepath.Join(dir, ".tmp.swp")
		if err := os.WriteFile(tmp, []byte("x = 2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, tf); err != nil {
			t.Fatal(err)
		}
		select {
		case <-w.Events:
		case <-time.After(3 * time.Second):
			t.Fatalf("save %d: no event after atomic rename", i)
		}
		// Drain any trailing duplicates.
		time.Sleep(100 * time.Millisecond)
		for len(w.Events) > 0 {
			<-w.Events
		}
	}
}

func TestWatcher_DiscoverNewTestFile(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "a_test.star")
	existingSrc := `def test_a():
    pass
`
	if err := os.WriteFile(existing, []byte(existingSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	w, err := newWatcher(dir, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	if err := w.Add(existing); err != nil {
		t.Fatal(err)
	}
	w.SetDiscovery([]string{dir}, nil, true)

	// Non-test file should not emit an event.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-w.Events:
		t.Fatalf("unexpected event for non-test file: %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}

	// New test file in a newly created subdirectory should be discovered.
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	added := filepath.Join(sub, "b_test.star")
	addedSrc := `def test_b():
    pass
`
	if err := os.WriteFile(added, []byte(addedSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-w.Events:
		if diff := cmp.Diff([]string{added}, ev.AffectedTests); diff != "" {
			t.Fatalf("AffectedTests mismatch (-want +got):\n%s", diff)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for newly created test file event")
	}
}

func TestWatcherHandleEventNoDeadlockWithRefresh(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.star")
	if err := os.WriteFile(f, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, err := NewWatcher(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	if err := w.Add(f); err != nil {
		t.Fatal(err)
	}

	// Producer: more events than the buffer holds.
	go func() {
		for range cap(w.Events) * 3 {
			w.handleEvent(fsnotify.Event{Name: f, Op: fsnotify.Write})
		}
	}()

	// Consumer: needs the write lock for each event it receives.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range cap(w.Events) + 5 {
			select {
			case ev := <-w.Events:
				_ = w.RefreshDependencies(ev.File)
			case <-time.After(3 * time.Second):
				return
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: consumer stuck")
	}

	// Let the producer refill the buffer and block on a further send.
	for i := 0; i < 200 && len(w.Events) < cap(w.Events); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	// Prove no stuck lock: write lock must be acquirable.
	ok := make(chan struct{})
	go func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		close(ok)
	}()

	select {
	case <-ok:
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock: write lock unobtainable (handleEvent blocked holding RLock)")
	}
}
