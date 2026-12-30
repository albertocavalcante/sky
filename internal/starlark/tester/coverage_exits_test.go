package tester

import (
	"context"
	"maps"
	"path/filepath"
	"sync"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/coverage"

	"go.starlark.net/starlark"
)

// hostOptions has a host function that runs fn on the calling thread.
func hostOptions(name string, fn func(*starlark.Thread)) Options {
	opts := DefaultOptions()
	opts.Coverage = true
	opts.CoverageCollector = coverage.NewCollector()
	opts.Predeclared[name] = starlark.NewBuiltin(name, func(thread *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		fn(thread)
		return starlark.None, nil
	})
	return opts
}

// Counts reach the report however a test ends. A cancelled thread is what a
// timeout leaves behind.
func TestCoverageOfTestsThatStop(t *testing.T) {
	for name, src := range map[string]string{
		"cancelled test": `def teardown(): #=1
    pass #=1

def test_a(): #=1
    stop() #=1
    x = 1 #=0
`,
		"cancelled module": `x = 1 #=1
stop() #=1
y = 2 #=0
`,
		"failing setup": `def setup(): #=1
    fail("no") #=1

def teardown(): #=1
    pass #=0

def test_a(): #=1
    pass #=0
`,
		"failing fixture": `def fixture_f(): #=1
    fail("no") #=1

def test_a(f): #=1
    pass #=0
`,
		"failing teardown": `def teardown(): #=1
    fail("no") #=1

def test_a(): #=1
    pass #=1
`,
	} {
		t.Run(name, func(t *testing.T) {
			opts := hostOptions("stop", func(thread *starlark.Thread) { thread.Cancel("stop") })
			r := New(opts)
			res, err := r.RunFile("t.star", []byte(src))
			if err == nil && !res.HasFailures() {
				t.Fatal("nothing failed")
			}
			checkHits(t, r.CoverageReport(), "t.star", src)
		})
	}
}

func TestCoverageOfCancelledRun(t *testing.T) {
	const src = `def test_a(): #=1
    stop() #=1
    x = 1 #=0

def test_b(): #=1
    pass #=0
`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := New(hostOptions("stop", func(thread *starlark.Thread) {
		cancel()
		thread.Cancel("stop")
	}))
	if _, err := r.RunFileContext(ctx, "t.star", []byte(src)); err == nil {
		t.Fatal("the run was not cancelled")
	}
	checkHits(t, r.CoverageReport(), "t.star", src)
}

func TestCoverageOfPanic(t *testing.T) {
	const src = `def test_a(): #=1
    boom() #=1
    x = 1 #=0
`
	r := New(hostOptions("boom", func(*starlark.Thread) { panic("boom") }))
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic")
			}
		}()
		_, _ = r.RunFile("t.star", []byte(src))
	}()
	checkHits(t, r.CoverageReport(), "t.star", src)
}

func TestCoverageOfFailingSetupFiles(t *testing.T) {
	const broken = `x = 1 #=1
fail("no") #=1
y = 2 #=0
`
	for _, name := range []string{"conftest.star", "p.star"} {
		t.Run(name, func(t *testing.T) {
			dir := loadTree(t, map[string]string{"MODULE.bazel": "", name: broken})
			opts := DefaultOptions()
			opts.Coverage = true
			if name == "p.star" {
				opts.Preludes = []string{filepath.Join(dir, name)}
			}
			r := New(opts)
			if _, err := r.RunFile(filepath.Join(dir, "t.star"), nil); err == nil {
				t.Fatal("the run succeeded")
			}
			checkHits(t, r.CoverageReport(), filepath.Join(dir, name), broken)
		})
	}
}

// Runners in parallel share a collector, and a runner can run again.
func TestCoverageOfParallelRunners(t *testing.T) {
	const lib = `def f(n): #=8
    return n #=800
`
	const src = "load(':lib.bzl', 'f')\ndef test_a():\n    for i in range(100):\n        f(i)\n"
	dir := loadTree(t, map[string]string{"MODULE.bazel": "", "lib.bzl": lib, "t.star": src})
	opts := labelOptions(nil)
	opts.Coverage = true
	opts.CoverageCollector = coverage.NewCollector()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := New(opts)
			for range 2 {
				if _, err := r.RunFile(filepath.Join(dir, "t.star"), []byte(src)); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	checkHits(t, opts.CoverageCollector.Report(), filepath.Join(dir, "lib.bzl"), lib)
}

// A file without statements is not in the report. One with statements is, also
// when none of them ran.
func TestCoverageOfFilesWithoutHits(t *testing.T) {
	const lib = `x = 1 #=0
`
	const src = `grab() #=1
load("@self//:lib.bzl", "x") #=1
`
	dir := loadTree(t, map[string]string{
		"MODULE.bazel":  "",
		"conftest.star": "# nothing here\n",
		"lib.bzl":       lib,
	})
	var running *starlark.Thread
	opts := hostOptions("grab", func(thread *starlark.Thread) { running = thread })
	opts.Loads = labelOptions(nil).Loads
	// The name is asked for before the loaded file runs, so this stops it
	// before its first statement.
	opts.Loads.RepoName = func(string) string {
		running.Cancel("stop")
		return "self"
	}
	for name, text := range map[string]string{"doc.star": "\"\"\"Docstring.\"\"\"\n", "empty.star": ""} {
		if _, err := New(opts).RunFile(filepath.Join(dir, name), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if paths := opts.CoverageCollector.Report().FilePaths(); len(paths) != 0 {
		t.Errorf("files without statements are in the report: %v", paths)
	}

	if _, err := New(opts).RunFile(filepath.Join(dir, "t.star"), []byte(src)); err == nil {
		t.Fatal("the load was not stopped")
	}
	rep := opts.CoverageCollector.Report()
	checkHits(t, rep, filepath.Join(dir, "lib.bzl"), lib)
	checkHits(t, rep, filepath.Join(dir, "t.star"), src)
	if paths := rep.FilePaths(); len(paths) != 2 {
		t.Errorf("report has %v, want lib.bzl and t.star", paths)
	}
}

// A test file can run again from disk, with other text, when a library loads
// it. Both runs count towards one file.
func TestCoverageOfOnePathWithTwoTexts(t *testing.T) {
	const onDisk = `a = 1
b = 2
c = 3
d = 4
def g():
    return a
`
	const src = `x = 1
load("//:lib.bzl", "f")
def test_a():
    f()
`
	dir := loadTree(t, map[string]string{
		"MODULE.bazel": "",
		"lib.bzl":      "load(\":t.star\", \"g\")\ndef f():\n    g()\n",
		"t.star":       onDisk,
	})
	path := filepath.Join(dir, "t.star")
	opts := labelOptions(nil)
	opts.Coverage = true
	r := New(opts)
	res, err := r.RunFile(path, []byte(src))
	if err != nil || res.HasFailures() {
		t.Fatalf("%v, %v", res, err)
	}
	// Lines 1 to 4 are statements of both texts, 5 and 6 only of the one on disk.
	want := map[int]int{1: 2, 2: 2, 3: 2, 4: 2, 5: 1, 6: 1}
	if got := r.CoverageReport().GetFile(path).Lines.Hits; !maps.Equal(got, want) {
		t.Errorf("hits = %v\nwant %v", got, want)
	}
}
