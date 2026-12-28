package tester

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/coverage"

	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
)

var hitMark = regexp.MustCompile(`#=(\d+)$`)

// wantHits reads the expected count of each line from a comment such as "#=2".
// A line without one must not be in the report at all.
func wantHits(t *testing.T, src string) map[int]int {
	t.Helper()
	want := make(map[int]int)
	for i, line := range strings.Split(src, "\n") {
		if m := hitMark.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatal(err)
			}
			want[i+1] = n
		}
	}
	return want
}

func checkHits(t *testing.T, rep *coverage.Report, path, src string) {
	t.Helper()
	fc := rep.GetFile(path)
	if fc == nil {
		t.Fatalf("%s is not in the report: %v", path, rep.FilePaths())
	}
	if want := wantHits(t, src); !maps.Equal(fc.Lines.Hits, want) {
		t.Errorf("%s: hits = %v\nwant %v", filepath.Base(path), fc.Lines.Hits, want)
	}
}

func TestCoverageHandCounted(t *testing.T) {
	for name, src := range map[string]string{
		"branches": `"""Module docstring."""

x = 1 #=1

def pick(n): #=1
    """Docstring."""
    if n > 5: #=2
        y = 2 #=0
    elif n == 1: #=2
        y = 3 #=1
    else:
        y = 4 #=1
    return y #=2
    y = 5

def test_a(): #=1
    assert.eq(pick(1), 3) #=1
    assert.eq(pick(2), 4) #=1
    if False: #=1
        pick(9) #=0
`,
		"loops": `def test_a(): #=1
    n = 0 #=1
    for i in range(5): #=1
        if i == 1: #=4
            continue #=1
        if i == 3: #=3
            break #=1
        n += i #=2
    for _ in []: #=1
        n = 9 #=0
    assert.eq(n, 2) #=1
`,
		"comprehensions": `def double(n): #=1
    return 2 * n #=2

def test_a(): #=1
    a = [ #=1
        double(i)
        for i in range(3)
        if i != 1
    ]
    b = {k: k for k in a} #=1
    c = [double(i) for i in []] #=1
    assert.eq( #=1
        (a, b, c),
        ([0, 4], {0: 0, 4: 4}, []),
    )
`,
		"functions": `def outer(): #=1
    def called(): #=1
        return 1 #=2
    def uncalled(n = called()): #=1
        def deeper(): #=0
            return 3 #=0
        return deeper #=0
    f = lambda: ( #=1
        called()
    )
    return f #=1

def never(): #=1
    a = 1 #=0
    b = a #=0

def test_a(): #=1
    assert.eq(outer()(), 1) #=1
`,
		"shared lines": `def test_a(): #=1
    a = 1; b = 2 #=2
    if a == b: a = 3 #=1
    for i in range(3): b += i #=4
    pass #=1
`,
		"failing test": `def test_a(): #=1
    a = 1 #=1
    assert.eq(a, 2) #=1
    a = 3 #=0
`,
		"parameters": `__test_params__ = {"test_a": [{"n": 1}, {"n": 2}]} #=1

def test_a(case): #=1
    if case["n"] == 2: #=2
        case["n"] #=1
`,
	} {
		t.Run(name, func(t *testing.T) {
			checkHits(t, covRun(t, "", "t.star", src, DefaultOptions()).CoverageReport(), "t.star", src)
		})
	}
}

func TestCoverageHandCountedFixtures(t *testing.T) {
	const conftest = `def fixture_f(): #=1
    return 1 #=2

def fixture_unused(): #=1
    return 2 #=0
`
	const prelude = `def helper(ok): #=1
    if ok: #=1
        return 1 #=1
    return 2 #=0
`
	const src = `def setup(): #=1
    pass #=2

def teardown(): #=1
    pass #=2

def test_a(f): #=1
    assert.eq(f, helper(True)) #=1

def test_b(f): #=1
    pass #=1
`
	dir := loadTree(t, map[string]string{"conftest.star": conftest, "p.star": prelude, "t.star": src})
	opts := DefaultOptions()
	opts.Preludes = []string{filepath.Join(dir, "p.star")}
	rep := covRun(t, dir, filepath.Join(dir, "t.star"), src, opts).CoverageReport()
	checkHits(t, rep, filepath.Join(dir, "p.star"), prelude)
	checkHits(t, rep, filepath.Join(dir, "t.star"), src)
	checkHits(t, rep, filepath.Join(dir, "conftest.star"), conftest)
}

// A module that several loads and names reach runs once per test file.
func TestCoverageHandCountedModules(t *testing.T) {
	const lib = `load(":dep.bzl", "dep") #=2

def f(n): #=2
    if n: #=2
        return dep() #=1
    return 0 #=1

def unused(): #=2
    return dep() #=0
`
	const dep = `def dep(): #=2
    return 1 #=1
`
	dir := loadTree(t, map[string]string{"MODULE.bazel": "", "lib.bzl": lib, "dep.bzl": dep})
	opts := labelOptions(nil)
	opts.Coverage = true
	opts.CoverageCollector = coverage.NewCollector()
	for i, src := range []string{
		"load('//:lib.bzl', 'f') #=1\nload(':lib.bzl', g = 'f') #=1\nload('lib.bzl', h = 'f') #=1\ndef test_a(): #=1\n    assert.eq(f(1), 1) #=1\n",
		"load('@//:lib.bzl', 'f') #=1\nload(':dep.bzl', 'dep') #=1\ndef test_a(): #=1\n    assert.eq(f(0), 0) #=1\n",
	} {
		path := filepath.Join(dir, fmt.Sprintf("t%d.star", i))
		writeFile(t, path, src)
		r := New(opts)
		if res, err := r.RunFile(path, []byte(src)); err != nil || !res.Tests[0].Passed {
			t.Fatalf("%v, %v", res, err)
		}
		checkHits(t, r.CoverageReport(), path, src)
	}
	rep := opts.CoverageCollector.Report()
	checkHits(t, rep, filepath.Join(dir, "lib.bzl"), lib)
	checkHits(t, rep, filepath.Join(dir, "dep.bzl"), dep)
}

// What ran before the error counts, and so does what did not run after it.
func TestCoverageOfFileThatFailsHalfWay(t *testing.T) {
	const lib = `a = 1 #=1

def zero(): #=1
    return 0 #=1

b = a // zero() #=1
c = 3 #=0

def g(): #=0
    return 1 #=0
`
	const src = `x = 1 #=1
load("//:lib.bzl", "g") #=1
def test_a(): #=0
    g() #=0
`
	dir := loadTree(t, map[string]string{"MODULE.bazel": "", "lib.bzl": lib, "t.star": src})
	opts := labelOptions(nil)
	opts.Coverage = true
	r := New(opts)
	if _, err := r.RunFile(filepath.Join(dir, "t.star"), []byte(src)); err == nil {
		t.Fatal("the load succeeded")
	}
	checkHits(t, r.CoverageReport(), filepath.Join(dir, "lib.bzl"), lib)
	checkHits(t, r.CoverageReport(), filepath.Join(dir, "t.star"), src)
}

// A program with markers must behave like one without: the same options, frozen
// modules, and the same error text.
func TestCoverageKeepsBehaviour(t *testing.T) {
	dir := loadTree(t, map[string]string{"MODULE.bazel": "", "lib.bzl": "L = [1]\nx = 1\nx = 2\ndef boom():\n    return L[5]\n"})
	src := []byte("load('//:lib.bzl', 'L', 'boom', 'x')\ndef test_ok():\n    assert.eq(x, 2)\ndef test_frozen():\n    L.append(2)\ndef test_error():\n    boom()\ndef test_loop():\n    assert.eq([i for i in range(3) if i], [1, 2])\n")
	resolve.AllowGlobalReassign = true
	defer func() { resolve.AllowGlobalReassign = false }()
	var got [2]string
	for i, enabled := range []bool{false, true} {
		opts := labelOptions(nil)
		opts.Coverage = enabled
		res, err := New(opts).RunFile(filepath.Join(dir, "t.star"), src)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res.Tests {
			got[i] += fmt.Sprintf("%s %v %v\n", r.Name, r.Passed, r.Error)
			if evalErr := (*starlark.EvalError)(nil); errors.As(r.Error, &evalErr) {
				got[i] += evalErr.Backtrace() + "\n"
			}
		}
	}
	if got[0] != got[1] || !strings.Contains(got[0], "frozen") || !strings.Contains(got[0], "lib.bzl:5") {
		t.Errorf("without coverage:\n%s\nwith coverage:\n%s", got[0], got[1])
	}
}

// Merging adds counts, and keeps a line missing only if no report reached it.
func TestCoverageMergedReports(t *testing.T) {
	const lib = `def f(n): #=3
    if n == 0: #=2
        return "zero" #=1
    if n == 1: #=1
        return "one" #=1
    return "many" #=0
`
	dir := loadTree(t, map[string]string{"MODULE.bazel": "", "lib.bzl": lib})
	var reports []*coverage.Report
	for i, body := range []string{"f(0)", "f(1)", "pass"} {
		path := filepath.Join(dir, fmt.Sprintf("t%d.star", i))
		src := "load('//:lib.bzl', 'f')\ndef test_a():\n    " + body + "\n"
		writeFile(t, path, src)
		reports = append(reports, covRun(t, dir, path, src, labelOptions(nil)).CoverageReport())
	}
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}} {
		merged := coverage.NewReport()
		for _, i := range order {
			merged.Merge(reports[i])
		}
		checkHits(t, merged, filepath.Join(dir, "lib.bzl"), lib)
		if fc := merged.GetFile(filepath.Join(dir, "lib.bzl")); fc.Lines.TotalLines != 6 || fc.Lines.CoveredLines != 5 {
			t.Errorf("covered %d of %d lines, want 5 of 6", fc.Lines.CoveredLines, fc.Lines.TotalLines)
		}
	}
}

func TestCoverageSourceOptIn(t *testing.T) {
	const src = "def test_a():\n    x = 1\n"
	for _, enabled := range []bool{false, true} {
		opts := DefaultOptions()
		opts.CoverageSource = enabled
		fc := covRun(t, "", "source_test.star", src, opts).CoverageReport().GetFile("source_test.star")
		if fc == nil {
			t.Fatal("missing coverage")
		}
		want := ""
		if enabled {
			want = src
		}
		if fc.Source != want {
			t.Errorf("enabled=%v source=%q, want %q", enabled, fc.Source, want)
		}
	}
}
