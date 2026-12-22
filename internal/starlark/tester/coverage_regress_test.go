package tester

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoverageRegistersExecutableLines(t *testing.T) {
	opts := DefaultOptions()
	opts.Coverage = true
	runner := New(opts)
	src := []byte("def test_a():\n    assert.eq(1, 1)\n\ndef never_called():\n    return len(\"a\")\n")
	if _, err := runner.RunFile("cov.star", src); err != nil {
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

func covRun(t *testing.T, dir, file, src string, opts Options) *Runner {
	t.Helper()
	opts.Coverage = true
	r := New(opts)
	if _, err := r.RunFile(file, []byte(src)); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCoverageFullyExecutedFunctionHasNoMissingLines(t *testing.T) {
	src := "def test_a():\n    x = 1\n    y = [\n        1,\n        2,\n    ]\n    return\n"
	r := covRun(t, "", "full.star", src, DefaultOptions())
	rep := r.CoverageReport()
	fc := rep.GetFile("full.star")
	if rep.TotalLines != rep.CoveredLines || rep.TotalLines == 0 {
		t.Errorf("total=%d covered=%d hits=%v; fully executed code must be 100%%", rep.TotalLines, rep.CoveredLines, fc.Lines.Hits)
	}
}

func TestCoverageUntakenBranchInConftestIsMissing(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "conftest.star")
	src := "def fixture_f():\n    if False:\n        return len(\"a\")\n    return 1\n"
	if err := os.WriteFile(conf, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	r := covRun(t, dir, filepath.Join(dir, "t.star"), "def test_a(f):\n    assert.eq(f, 1)\n", DefaultOptions())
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
	src := "def test_a():\n    if False:\n        return len(\"a\")\n    assert.eq(1, 1)\n"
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
	src := "def test_branch():\n    def nested():\n        unseen = 3\n        return unseen\n    if bool(1):\n        hit = 1\n    else:\n        miss = 2\n    assert.eq(hit, 1)\n"
	r := covRun(t, "", "branches.star", src, DefaultOptions())
	fc := r.CoverageReport().GetFile("branches.star")
	if fc == nil {
		t.Fatal("missing file coverage")
	}
	for _, tc := range []struct {
		line    int
		covered bool
	}{{3, false}, {4, false}, {6, true}, {8, false}} {
		n, ok := fc.Lines.Hits[tc.line]
		if !ok || (n > 0) != tc.covered {
			t.Errorf("line %d hits=%d present=%v; want covered=%v, all=%v", tc.line, n, ok, tc.covered, fc.Lines.Hits)
		}
	}
}

func TestCoverageLargeFunctionIncludesLateStatements(t *testing.T) {
	var src strings.Builder
	src.WriteString("def test_large():\n")
	for i := 0; i < 5000; i++ {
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
	src := "def helper():\n    if bool(1):\n        hit = 1\n    else:\n        miss = 2\n    return hit\n"
	if err := os.WriteFile(module, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	r := covRun(t, dir, test, "load(\"helper.star\", \"helper\")\ndef test_load():\n    assert.eq(helper(), 1)\n", DefaultOptions())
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
	src := []byte("def test_value():\n    x = 2\n    assert.eq(x * 3, 6)\n")
	for _, enabled := range []bool{false, true} {
		opts := DefaultOptions()
		opts.Coverage = enabled
		result, err := New(opts).RunFile("semantics.star", src)
		if err != nil || result == nil || len(result.Tests) != 1 || !result.Tests[0].Passed {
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
		if err != nil || result == nil || len(result.Tests) != 1 || !result.Tests[0].Passed {
			t.Fatalf("coverage=%v: result=%+v, error=%v", enabled, result, err)
		}
	}
}

func TestCoverageUsesResolvedPathsForTestAndLoadedModule(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	link := filepath.Join(root, "link")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	testPath := filepath.Join(real, "test_a.star")
	modulePath := filepath.Join(real, "lib.star")
	src := []byte("load(\"lib.star\", \"f\")\ndef test_a():\n    assert.eq(f(), 1)\n")
	if err := os.WriteFile(testPath, src, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modulePath, []byte("def f():\n    return 1\n"), 0644); err != nil {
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
	if _, err := runner.RunFile(filepath.Join(link, "test_a.star"), src); err != nil {
		t.Fatal(err)
	}
	report := runner.CoverageReport()
	if report.GetFile(resolvedTest) == nil || report.GetFile(resolvedModule) == nil || report.GetFile(filepath.Join(link, "test_a.star")) != nil {
		t.Fatalf("paths=%v", report.FilePaths())
	}
}

func TestCoveragePreservesSymlinkedTestLoadResolution(t *testing.T) {
	root := t.TempDir()
	real, alias := filepath.Join(root, "real"), filepath.Join(root, "alias")
	for _, dir := range []string{real, alias} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	src := []byte("load(\"lib.star\", \"value\")\ndef test_a():\n    assert.eq(value, 1)\n")
	target := filepath.Join(real, "test.star")
	if err := os.WriteFile(target, src, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alias, "lib.star"), []byte("value = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "lib.star"), []byte("value = 2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(alias, "test.star")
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
