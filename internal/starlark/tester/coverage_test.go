package tester

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func covRun(t *testing.T, dir, file, src string, opts Options) *Runner {
	t.Helper()
	opts.Coverage = true
	r := New(opts)
	if _, err := r.RunFile(file, []byte(src)); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCoverageRegistersExecutableLines(t *testing.T) {
	opts := DefaultOptions()
	opts.Coverage = true
	runner := New(opts)

	src := `def test_a():
    assert.eq(1, 1)

def never_called():
    return len("a")
`
	if _, err := runner.RunFile("cov.star", []byte(src)); err != nil {
		t.Fatal(err)
	}

	rep := runner.CoverageReport()
	fc := rep.GetFile("cov.star")
	if fc == nil {
		t.Fatal("no coverage for file")
	}

	// The compiler attributes the call in never_called's body to line 5.
	if n, ok := fc.Lines.Hits[5]; !ok || n != 0 {
		t.Errorf("unexecuted function line 5 not registered with 0 hits: %v", fc.Lines.Hits)
	}
	if rep.TotalLines < 3 || rep.CoveredLines == rep.TotalLines {
		t.Errorf("total=%d covered=%d, want missing lines", rep.TotalLines, rep.CoveredLines)
	}
}

func TestCoverageFullyExecutedFunctionHasNoMissingLines(t *testing.T) {
	src := `def test_a():
    x = 1
    y = [
        1,
        2,
    ]
    return
`
	r := covRun(t, "", "full.star", src, DefaultOptions())
	rep := r.CoverageReport()
	fc := rep.GetFile("full.star")
	if rep.TotalLines != rep.CoveredLines || rep.TotalLines == 0 {
		t.Errorf(
			"total=%d covered=%d hits=%v; fully executed code must be 100%%",
			rep.TotalLines,
			rep.CoveredLines,
			fc.Lines.Hits,
		)
	}
}

func TestCoverageUntakenBranchInConftestIsMissing(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "conftest.star")
	conftestSrc := `def fixture_f():
    if False:
        return len("a")
    return 1
`
	if err := os.WriteFile(conf, []byte(conftestSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	testSrc := `def test_a(f):
    assert.eq(f, 1)
`
	r := covRun(t, dir, filepath.Join(dir, "t.star"), testSrc, DefaultOptions())
	rep := r.CoverageReport()

	canonicalConf, err := filepath.EvalSymlinks(conf)
	if err != nil {
		t.Fatal(err)
	}

	fc := rep.GetFile(canonicalConf)
	if fc == nil {
		t.Fatalf("conftest not tracked: %v", rep.FilePaths())
	}
	if n, ok := fc.Lines.Hits[3]; !ok || n != 0 {
		t.Errorf("conftest untaken line 3 not registered with 0 hits: %v", fc.Lines.Hits)
	}
}

func TestCoverageFirstFunctionUntakenBranchIsMissing(t *testing.T) {
	// The file starts with a def, so its position equals the module initializer's.
	src := `def test_a():
    if False:
        return len("a")
    assert.eq(1, 1)
`
	r := covRun(t, "", "first.star", src, DefaultOptions())
	fc := r.CoverageReport().GetFile("first.star")
	if n, ok := fc.Lines.Hits[3]; !ok || n != 0 {
		t.Errorf("untaken branch line 3 not registered with 0 hits: %v", fc.Lines.Hits)
	}
}

func TestCoverageDoesNotRecordLineZero(t *testing.T) {
	r := covRun(t, "", "noop.star", "def test_noop(): pass\n", DefaultOptions())
	for _, fc := range r.CoverageReport().Files {
		if _, ok := fc.Lines.Hits[0]; ok {
			t.Fatalf("line zero in %s: %v", fc.Path, fc.Lines.Hits)
		}
	}
}

func TestCoverageAssignmentOnlyBranchAndUncalledNested(t *testing.T) {
	src := `def test_branch():
    def nested():
        unseen = 3
        return unseen
    if bool(1):
        hit = 1
    else:
        miss = 2
    assert.eq(hit, 1)
`
	r := covRun(t, "", "branches.star", src, DefaultOptions())
	fc := r.CoverageReport().GetFile("branches.star")
	if fc == nil {
		t.Fatal("missing file coverage")
	}

	checks := []struct {
		line    int
		covered bool
	}{
		{line: 3, covered: false},
		{line: 4, covered: false},
		{line: 6, covered: true},
		{line: 8, covered: false},
	}
	for _, tc := range checks {
		n, ok := fc.Lines.Hits[tc.line]
		if !ok || (n > 0) != tc.covered {
			t.Errorf(
				"line %d hits=%d present=%v; want covered=%v, all=%v",
				tc.line,
				n,
				ok,
				tc.covered,
				fc.Lines.Hits,
			)
		}
	}
}

func TestCoverageLargeFunctionIncludesLateStatements(t *testing.T) {
	var src strings.Builder
	src.WriteString("def test_large():\n")
	for i := range 5000 {
		fmt.Fprintf(&src, "    v = %d\n", i)
	}
	src.WriteString("    assert.eq(v, 4999)\n")

	r := covRun(t, "", "large.star", src.String(), DefaultOptions())
	fc := r.CoverageReport().GetFile("large.star")
	if fc == nil || fc.Lines.Hits[5001] == 0 || fc.Lines.Hits[5002] == 0 {
		t.Fatalf("late statement lines missing: %+v", fc)
	}
}

func TestCoverageTracksLoadedModuleStatements(t *testing.T) {
	dir := t.TempDir()
	module := filepath.Join(dir, "helper.star")
	test := filepath.Join(dir, "test.star")
	moduleSrc := `def helper():
    if bool(1):
        hit = 1
    else:
        miss = 2
    return hit
`
	if err := os.WriteFile(module, []byte(moduleSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	testSrc := `load("helper.star", "helper")

def test_load():
    assert.eq(helper(), 1)
`
	r := covRun(t, dir, test, testSrc, DefaultOptions())

	// The loader canonicalizes symlinks, including macOS /var -> /private/var.
	resolved, err := filepath.EvalSymlinks(module)
	if err != nil {
		t.Fatal(err)
	}

	fc := r.CoverageReport().GetFile(resolved)
	if fc == nil {
		t.Fatalf("missing loaded module %q: %v", resolved, r.CoverageReport().FilePaths())
	}
	if fc.Lines.Hits[3] == 0 {
		t.Errorf("executed assignment not covered: %v", fc.Lines.Hits)
	}
	if n, ok := fc.Lines.Hits[5]; !ok || n != 0 {
		t.Errorf("untaken assignment missing: %v", fc.Lines.Hits)
	}
}

func TestCoverageDoesNotChangeTestResults(t *testing.T) {
	src := []byte(`def test_value():
    x = 2
    assert.eq(x * 3, 6)
`)
	for _, enabled := range []bool{false, true} {
		opts := DefaultOptions()
		opts.Coverage = enabled
		result, err := New(opts).RunFile("semantics.star", src)
		passed := err == nil &&
			result != nil &&
			len(result.Tests) == 1 &&
			result.Tests[0].Passed
		if !passed {
			t.Fatalf("coverage=%v result=%+v error=%v", enabled, result, err)
		}
	}
}

func TestCoveragePreservesBOMHandling(t *testing.T) {
	src := []byte("\xef\xbb\xbfdef test_bom():\n    assert.eq(1, 1)\n")
	for _, enabled := range []bool{false, true} {
		opts := DefaultOptions()
		opts.Coverage = enabled
		result, err := New(opts).RunFile("bom.star", src)
		passed := err == nil &&
			result != nil &&
			len(result.Tests) == 1 &&
			result.Tests[0].Passed
		if !passed {
			t.Fatalf("coverage=%v: result=%+v, error=%v", enabled, result, err)
		}
	}
}

func TestCoverageUsesResolvedPathsForTestAndLoadedModule(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	linkDir := filepath.Join(root, "link")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	testPath := filepath.Join(realDir, "test_a.star")
	modulePath := filepath.Join(realDir, "lib.star")
	src := []byte(`load("lib.star", "f")

def test_a():
    assert.eq(f(), 1)
`)
	moduleSrc := `def f():
    return 1
`
	if err := os.WriteFile(testPath, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modulePath, []byte(moduleSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	resolvedTest, err := filepath.EvalSymlinks(testPath)
	if err != nil {
		t.Fatal(err)
	}
	resolvedModule, err := filepath.EvalSymlinks(modulePath)
	if err != nil {
		t.Fatal(err)
	}

	opts := DefaultOptions()
	opts.Coverage = true
	runner := New(opts)
	linkTestPath := filepath.Join(linkDir, "test_a.star")
	if _, err := runner.RunFile(linkTestPath, src); err != nil {
		t.Fatal(err)
	}

	report := runner.CoverageReport()
	hasResolvedPaths := report.GetFile(resolvedTest) != nil &&
		report.GetFile(resolvedModule) != nil &&
		report.GetFile(linkTestPath) == nil
	if !hasResolvedPaths {
		t.Fatalf("paths=%v", report.FilePaths())
	}
}

func TestCoveragePreservesSymlinkedTestLoadResolution(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	aliasDir := filepath.Join(root, "alias")
	for _, dir := range []string{realDir, aliasDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	src := []byte(`load("lib.star", "value")

def test_a():
    assert.eq(value, 1)
`)
	target := filepath.Join(realDir, "test.star")
	if err := os.WriteFile(target, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(aliasDir, "lib.star"), []byte("value = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "lib.star"), []byte("value = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(aliasDir, "test.star")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	opts := DefaultOptions()
	opts.Coverage = true
	result, err := New(opts).RunFile(link, src)
	if err != nil || len(result.Tests) != 1 || !result.Tests[0].Passed {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}
