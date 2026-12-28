package buildtools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/warn"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// chainedWorkspace has a BUILD file that loads mid.bzl, which loads leaf.bzl.
func chainedWorkspace(t *testing.T) (root, path string, content []byte) {
	t.Helper()
	content = []byte("load(\"//tools:mid.bzl\", \"helper\")\n\nhelper(\"x\")\n")
	root = writeWorkspace(t, map[string]string{
		"MODULE.bazel":   "",
		"tools/BUILD":    "",
		"tools/mid.bzl":  "load(\":leaf.bzl\", _leaf = \"leaf\")\n\nhelper = _leaf\n",
		"tools/leaf.bzl": leafMacro,
		"p/BUILD":        string(content),
	})
	return root, filepath.Join(root, "p", "BUILD"), content
}

// The two have one size, so that only the content can tell them apart. Only the
// first is a macro.
const (
	leafMacro = "def leaf(name):\n    native.genrule(name = name)\n"
	leafPlain = "def leaf(name):\n    len_or_nothing(name = name)\n"
)

func lintIn(t *testing.T, d *linter.Driver, path string, content []byte, root string) []linter.Finding {
	t.Helper()
	findings, err := d.RunContentInWorkspace(path, content, root)
	if err != nil {
		t.Fatal(err)
	}
	return findings
}

func TestSecondEditParsesNoLoadedFile(t *testing.T) {
	root, path, content := chainedWorkspace(t)
	d := allRulesDriver(t)
	lintIn(t, d, path, content, root)

	parses, looks := stats.loads.Load(), stats.looks.Load()
	findings := lintIn(t, d, path, append(content, "helper(\"y\")\n"...), root)
	if got := countRule(findings, "positional-args"); got != 2 {
		t.Errorf("%d positional-args findings, want 2", got)
	}
	if got := stats.loads.Load() - parses; got != 0 {
		t.Errorf("%d parses of loaded files, want none", got)
	}
	// mid.bzl and leaf.bzl, once each: all sets of rules share the looks.
	if got := stats.looks.Load() - looks; got != 2 {
		t.Errorf("%d looks at loaded files, want 2", got)
	}
}

// An edit of the linted buffer must see each change of the files that it loads,
// even one that keeps the size and the time of a file.
func TestLaterEditSeesChangedLoadedFiles(t *testing.T) {
	root, path, content := chainedWorkspace(t)
	leaf := filepath.Join(root, "tools", "leaf.bzl")
	d := allRulesDriver(t)
	stamp := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, step := range []struct {
		leaf string // "" removes the file
		want int
	}{{leafPlain, 0}, {leafMacro, 1}, {leafPlain, 0}, {"", 0}, {leafMacro, 1}, {"def (\n", 0}, {leafMacro, 1}} {
		var err error
		if step.leaf == "" {
			err = os.Remove(leaf)
		} else if err = os.WriteFile(leaf, []byte(step.leaf), 0o644); err == nil {
			err = os.Chtimes(leaf, stamp, stamp)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := countRule(lintIn(t, d, path, content, root), "positional-args"); got != step.want {
			t.Errorf("step %d: %d positional-args findings, want %d", i, got, step.want)
		}
	}
}

// Once nothing changed for a while, a look at a file replaces reading it. The
// change keeps the size and the time of the file.
func TestLaterEditSkipsReadingUnchangedFiles(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("files have no state here")
	}
	root, path, content := chainedWorkspace(t)
	leaf := filepath.Join(root, "tools", "leaf.bzl")
	info, err := os.Stat(leaf)
	if err != nil {
		t.Fatal(err)
	}
	d := allRulesDriver(t)
	lint := func(step string, want int, wantRead bool) {
		t.Helper()
		before := stats.reads.Load()
		if got := countRule(lintIn(t, d, path, content, root), "positional-args"); got != want {
			t.Errorf("%s: %d positional-args findings, want %d", step, got, want)
		}
		if got := stats.reads.Load() - before; (got > 0) != wantRead {
			t.Errorf("%s: %d reads", step, got)
		}
	}
	settle := func() { time.Sleep(2100 * time.Millisecond) }

	settle()
	lint("first", 1, true)
	if pass := lintedState(t, root); !pass.Known() {
		t.Skip("the file system of the temporary directory does not keep the time of a change")
	}
	lint("unchanged", 1, false)
	lint("still unchanged", 1, false)
	if err := os.WriteFile(leaf, []byte(leafPlain), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(leaf, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	settle()
	lint("changed a while ago", 0, true)
	lint("unchanged since", 0, false)
	if err := os.Remove(leaf); err != nil {
		t.Fatal(err)
	}
	lint("removed", 0, true)
	lint("still missing", 0, false)
	if err := os.WriteFile(leaf, []byte(leafMacro), 0o644); err != nil {
		t.Fatal(err)
	}
	lint("back", 1, true)
}

// lintedState returns the state that a rule sees for the leaf of a workspace.
func lintedState(t *testing.T, root string) linter.FileState {
	t.Helper()
	var state linter.FileState
	registry := linter.NewRegistry()
	if err := registry.Register(&linter.Rule{Name: "look", Run: func(pass *linter.Pass) (any, error) {
		state = pass.FileState("tools/leaf.bzl")
		return nil, nil
	}}); err != nil {
		t.Fatal(err)
	}
	lintIn(t, linter.NewDriver(registry), filepath.Join(root, "p", "BUILD"), nil, root)
	return state
}

// A read that fails can succeed later although the file did not change.
func TestFailedReadIsTriedAgain(t *testing.T) {
	const main = "load(\"//:leaf.bzl\", \"leaf\")\n\nleaf(\"x\")\n"
	var failure error
	cache := newLoadCache()
	for i, step := range []struct {
		failure error
		want    int
	}{{errors.New("too many open files"), 0}, {nil, 1}} {
		failure = step.failure
		read := func(string) ([]byte, linter.FileState, error) {
			if failure != nil {
				return nil, linter.FileState{}, failure
			}
			return []byte(leafMacro), linter.FileState{}, nil
		}
		l := &loads{cache: cache, call: newLoadRun(), root: "r", limit: linter.DefaultLoadCacheBytes,
			readState: read, state: func(string) linter.FileState { return linter.FileState{} }}
		f, err := build.Parse("BUILD", []byte(main))
		if err != nil {
			t.Fatal(err)
		}
		if got := len(buildtoolsCheck("positional-args", l)(f)); got != step.want {
			t.Errorf("step %d: %d findings, want %d", i, got, step.want)
		}
	}
}

// The reader of a call can return the text of an unsaved buffer.
func TestLaterRunSeesWhatItsReaderReturns(t *testing.T) {
	const leafCurrent = "def leaf(name):\n    \"\"\"Makes a rule.\"\"\"\n    native.genrule(name = name)\n"
	const leafOld = "def leaf(name):\n    \"\"\"Makes a rule.\n\n    Deprecated:\n        use new instead.\n    \"\"\"\n    native.genrule(name = name)\n"
	const main = "load(\"//:leaf.bzl\", \"leaf\")\n\nleaf(\"x\")\n"
	cache := newLoadCache()
	for i, step := range []struct {
		leaf string
		want int
	}{{leafCurrent, 0}, {leafOld, 1}, {leafCurrent, 0}} {
		l := &loads{cache: cache, call: newLoadRun(), root: "r", limit: linter.DefaultLoadCacheBytes,
			readFile: func(string) ([]byte, error) { return []byte(step.leaf), nil }}
		f, err := build.Parse("BUILD", []byte(main))
		if err != nil {
			t.Fatal(err)
		}
		if got := len(buildtoolsCheck("deprecated-function", l)(f)); got != step.want {
			t.Errorf("step %d: %d findings, want %d", i, got, step.want)
		}
	}
}

// A driver keeps the files of all buffers. A lint reads only those that its own
// buffer can reach.
func TestLaterEditReadsOnlyReachableFiles(t *testing.T) {
	root, path, content := chainedWorkspace(t)
	other := filepath.Join(root, "q", "BUILD")
	d := allRulesDriver(t)
	lintIn(t, d, path, content, root)

	for _, step := range []struct {
		content string
		looks   int64
	}{
		{"x = 1\n", 0},
		{"load(\"//tools:leaf.bzl\", \"leaf\")\n\nleaf(\"x\")\n", 1},
	} {
		before := stats.looks.Load()
		lintIn(t, d, other, []byte(step.content), root)
		if got := stats.looks.Load() - before; got != step.looks {
			t.Errorf("%q: %d looks at loaded files, want %d", step.content, got, step.looks)
		}
	}
}

// A file that the cache has not read yet can load one that it has, which changed.
func TestNewFileSeesChangeOfACachedOne(t *testing.T) {
	root, path, content := chainedWorkspace(t)
	d := allRulesDriver(t)
	lintIn(t, d, path, content, root)

	for name, text := range map[string]string{
		"leaf.bzl": leafPlain,
		"new.bzl":  "load(\":mid.bzl\", _helper = \"helper\")\n\nwrapped = _helper\n",
	} {
		if err := os.WriteFile(filepath.Join(root, "tools", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edited := []byte("load(\"//tools:new.bzl\", \"wrapped\")\n\nwrapped(\"x\")\n")
	if got := countRule(lintIn(t, d, path, edited, root), "positional-args"); got != 0 {
		t.Errorf("%d positional-args findings, want none: leaf is no macro now", got)
	}
}

// The checks open a loaded file only if they need it, so the cache must not open
// more. leaf.bzl of this workspace is loaded and never used.
func TestLaterEditOpensNoUnusedFile(t *testing.T) {
	content := []byte("load(\"//tools:mid.bzl\", \"helper\")\n\nhelper(\"x\")\n")
	root := writeWorkspace(t, map[string]string{
		"MODULE.bazel":   "",
		"tools/BUILD":    "",
		"tools/mid.bzl":  "load(\":leaf.bzl\", \"leaf\")\n\ndef helper(name):\n    native.genrule(name = name)\n",
		"tools/leaf.bzl": leafMacro,
	})
	path := filepath.Join(root, "p", "BUILD")
	d := allRulesDriver(t)
	lintIn(t, d, path, content, root)

	parses, looks := stats.loads.Load(), stats.looks.Load()
	lintIn(t, d, path, content, root)
	if got := stats.loads.Load() - parses; got != 0 {
		t.Errorf("%d parses of loaded files, want none", got)
	}
	if got := stats.looks.Load() - looks; got != 1 {
		t.Errorf("%d looks at loaded files, want only mid.bzl", got)
	}
}

// A call does not wait for another one that is using the cache.
func TestBusyCacheDoesNotBlockACheck(t *testing.T) {
	cache := newLoadCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	l := &loads{cache: cache, call: newLoadRun(), limit: linter.DefaultLoadCacheBytes,
		readFile: func(string) ([]byte, error) { return []byte(deprecatedHelper), nil }}
	f, err := build.Parse("BUILD", []byte("load(\"//:h.bzl\", \"helper\")\n\nhelper(\"x\")\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(buildtoolsCheck("deprecated-function", l)(f)); got != 1 {
		t.Errorf("%d findings, want 1", got)
	}
}

func TestPanickingCheckLeavesNoReader(t *testing.T) {
	cache := newLoadCache()
	l := &loads{cache: cache, call: newLoadRun(), limit: linter.DefaultLoadCacheBytes,
		readFile: func(string) ([]byte, error) { return nil, os.ErrNotExist }}
	func() {
		defer func() { _ = recover() }()
		l.run(&build.File{}, allFiles, func(*build.File, *warn.FileReader) []*warn.LinterFinding {
			panic("check")
		})
	}()
	if !cache.mu.TryLock() {
		t.Fatal("the cache stays locked")
	}
	defer cache.mu.Unlock()
	if len(cache.readers) != 0 {
		t.Errorf("%d readers, want none", len(cache.readers))
	}
}

func TestCallsAtTheSameTimeShareTheCache(t *testing.T) {
	d := allRulesDriver(t)
	var wg sync.WaitGroup
	for i := range 4 {
		root, path, content := chainedWorkspace(t)
		if i%2 == 0 {
			if err := os.WriteFile(filepath.Join(root, "tools", "leaf.bzl"), []byte(leafPlain), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 20 {
					findings, err := d.RunContentInWorkspace(path, content, root)
					if got, want := countRule(findings, "positional-args"), i%2; err != nil || got != want {
						t.Errorf("workspace %d: %d findings, want %d, err %v", i, got, want, err)
						return
					}
				}
			}()
		}
	}
	wg.Wait()
}
