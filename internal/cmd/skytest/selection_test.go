package skytest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

const selectionTestFile = `def test_one():
    assert.eq(1, 1)

def test_two():
    assert.eq(2, 2)
`

func writeSelectionFile(t *testing.T) (dir, file string) {
	t.Helper()
	dir = t.TempDir()
	file = filepath.Join(dir, "test_sel.star")
	if err := os.WriteFile(file, []byte(selectionTestFile), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, file
}

func runSkytest(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = RunWithIO(context.Background(), args, nil, &out, &errb)
	return code, out.String(), errb.String()
}

func TestRun_SelectionMatchingNothingIsAnError(t *testing.T) {
	dir, file := writeSelectionFile(t)
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"unknown :: name", []string{file + "::nonexistent"}, `no test named "nonexistent"`},
		{"one of two names unknown", []string{file + "::test_one", file + "::nope"}, `no test named "nope"`},
		{"-k matches nothing", []string{"-k", "nomatch", file}, "-allow-empty"},
		{"-m matches nothing", []string{"-m", "slow", file}, "-allow-empty"},
		{"directory selector, unknown name", []string{dir + "::nope"}, `no test named "nope"`},
		{"glob in selector path", []string{filepath.Join(dir, "*_sel.star") + "::test_one"}, "glob patterns are not supported"},
		{"empty name", []string{file + "::"}, "missing test name"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runSkytest(t, tc.args...)
			if code != exitError {
				t.Fatalf("exit = %d, want %d\nstderr: %s", code, exitError, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantErr)
			}
		})
	}
}

func TestRun_DirectorySelectorAppliesToFilesBelow(t *testing.T) {
	dir, _ := writeSelectionFile(t)
	t.Chdir(dir)
	code, stdout, stderr := runSkytest(t, "-v", ".::test_two")
	if code != exitOK {
		t.Fatalf("exit = %d, want 0\nstderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "test_two") || strings.Contains(stdout, "test_one") {
		t.Errorf("only test_two should run; stdout:\n%s", stdout)
	}
}

func TestRun_ValidSelectionStillPasses(t *testing.T) {
	_, file := writeSelectionFile(t)
	for _, args := range [][]string{{file + "::test_one"}, {"-k", "two", file}, {file}} {
		if code, _, stderr := runSkytest(t, args...); code != exitOK {
			t.Errorf("args %v: exit = %d, want 0\nstderr: %s", args, code, stderr)
		}
	}
}

func TestRun_EmptyDirectoryIsAnError(t *testing.T) {
	code, _, stderr := runSkytest(t, t.TempDir())
	if code != exitError || !strings.Contains(stderr, "no test files found") {
		t.Errorf("exit = %d, stderr = %q; want %d and 'no test files found'", code, stderr, exitError)
	}
}

func TestRun_UnwritableCoverageReportFails(t *testing.T) {
	_, file := writeSelectionFile(t)
	bad := filepath.Join(t.TempDir(), "missing-dir", "c.json")
	code, _, stderr := runSkytest(t, "-coverage", "-coverprofile", bad, file)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\nstderr: %s", code, exitError, stderr)
	}
}

func TestParseSelectors(t *testing.T) {
	paths, sels, err := parseSelectors([]string{"a.star::t1", "dir", "::t2", "a.star::t3"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(paths, ","); got != "a.star,dir,.,a.star" {
		t.Errorf("paths = %s", got)
	}
	if len(sels) != 3 || sels[1] != (selector{".", "t2"}) {
		t.Errorf("selectors = %+v", sels)
	}
}

func TestRun_AllowEmptyAcceptsEmptyFilter(t *testing.T) {
	_, file := writeSelectionFile(t)
	code, _, stderr := runSkytest(t, "-allow-empty", "-k", "nomatch", file)
	if code != exitOK || !strings.Contains(stderr, "allowed by -allow-empty") {
		t.Errorf("exit = %d, stderr = %q; want 0 with a note", code, stderr)
	}
	// It does not excuse a typo in a ::name selector.
	if code, _, _ := runSkytest(t, "-allow-empty", file+"::nope"); code != exitError {
		t.Errorf("exit = %d, want %d for an unknown ::name", code, exitError)
	}
}

// Fail-fast stops before a.star runs; its selector must not be judged.
func TestRun_FailFastDoesNotFalselyReportUnrunSelector(t *testing.T) {
	dir := t.TempDir()
	fail := filepath.Join(dir, "fail_test.star")
	a := filepath.Join(dir, "z_test.star")
	if err := os.WriteFile(fail, []byte("def test_f():\n    assert.eq(1, 2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a, []byte("def test_a():\n    assert.eq(1, 1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runSkytest(t, "-x", fail, a+"::test_a")
	if code != exitFailed {
		t.Errorf("exit = %d, want %d", code, exitFailed)
	}
	if strings.Contains(stderr, "no test named") {
		t.Errorf("false selection error: %s", stderr)
	}
}

func TestRun_FilterAndSelectorBothApply(t *testing.T) {
	_, file := writeSelectionFile(t)
	code, _, stderr := runSkytest(t, "-k", "two", file+"::test_one")
	if code != exitError || !strings.Contains(stderr, "filter also applies") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
	if code, _, stderr := runSkytest(t, "-k", "one", file+"::test_one"); code != exitOK {
		t.Errorf("exit = %d, stderr = %s", code, stderr)
	}
}

func TestRun_DirectorySelectorHintsAtRecursive(t *testing.T) {
	dir, _ := writeSelectionFile(t)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "test_deep.star"), []byte("def test_deep():\n    pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runSkytest(t, dir+"::test_deep")
	if code != exitError || !strings.Contains(stderr, "use -r") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
	if code, _, stderr := runSkytest(t, "-r", dir+"::test_deep"); code != exitOK {
		t.Errorf("with -r: exit = %d, stderr = %s", code, stderr)
	}
}

func TestRun_VerbosePrintsSkippedDirectories(t *testing.T) {
	dir, _ := writeSelectionFile(t)
	for _, d := range []string{".git", "node_modules", "vendor"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, d, "test_x.star"), []byte("def test_x():\n    pass\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, stdout, stderr := runSkytest(t, "-v", "-r", dir)
	for _, want := range []string{".git", "node_modules"} {
		if !strings.Contains(stderr, "skipping directory "+filepath.Join(dir, want)) {
			t.Errorf("stderr lacks skip notice for %s: %s", want, stderr)
		}
	}
	if strings.Contains(stderr, "vendor") {
		t.Errorf("vendor must not be skipped: %s", stderr)
	}
	if strings.Count(stdout, "FILE  ") != 2 { // the file in dir and vendor/test_x.star
		t.Errorf("expected 2 files (incl. vendor):\n%s", stdout)
	}
}

func TestRun_FilePathIsRelativeToCwd(t *testing.T) {
	dir, _ := writeSelectionFile(t)
	t.Chdir(dir)
	_, stdout, _ := runSkytest(t, "test_sel.star")
	if !strings.Contains(stdout, "FILE  test_sel.star\n") {
		t.Errorf("stdout = %q", stdout)
	}
}

func TestRunTests_WatchReportsBadSelection(t *testing.T) {
	_, file := writeSelectionFile(t)
	var out, errb bytes.Buffer
	sel := selectionInput{Files: []string{file}, Selectors: []selector{{path: file, name: "nope"}}}
	runTests(context.Background(), []string{file}, tester.DefaultOptions(), sel, &tester.TextReporter{}, &out, &errb)
	if !strings.Contains(errb.String(), `no test named "nope"`) {
		t.Errorf("stderr = %q", errb.String())
	}
	if !strings.Contains(out.String(), `Selection error: no test named "nope"`) {
		t.Errorf("summary = %q", out.String())
	}
}

func TestParseSelectors_GlobRejectionSkipsExistingPaths(t *testing.T) {
	dir := t.TempDir()
	lit := filepath.Join(dir, "tests[1]")
	if err := os.Mkdir(lit, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := parseSelectors([]string{filepath.Join(lit, "x_test.star") + "::test_a"}); err == nil {
		t.Error("nonexistent path with glob characters should be rejected")
	}
	file := filepath.Join(lit, "x_test.star")
	if err := os.WriteFile(file, []byte("def test_a():\n    pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, sels, err := parseSelectors([]string{file + "::test_a"}); err != nil || len(sels) != 1 {
		t.Errorf("existing literal path rejected: %v", err)
	}
	if code, _, stderr := runSkytest(t, file+"::test_a"); code != exitOK {
		t.Errorf("exit = %d, stderr = %s", code, stderr)
	}
}

// Under --affected-only a watch re-run covers a subset of the discovered
// files; a selector for an unaffected file must not be reported.
func TestCheckSelection_AffectedSubsetIsNotJudged(t *testing.T) {
	all := []string{"a_test.star", "b_test.star"}
	result := &tester.RunResult{Files: []tester.FileResult{{Path: "a_test.star", Tests: []tester.TestResult{{Name: "test_a", Passed: true}}}}}
	problems, _ := checkSelection(result, selectionInput{Files: all, Selectors: []selector{{path: "b_test.star", name: "test_b"}}})
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
}

func TestRunTests_WatchSubsetDoesNotReportUnaffectedSelector(t *testing.T) {
	dir, a := writeSelectionFile(t)
	b := filepath.Join(dir, "test_other.star")
	if err := os.WriteFile(b, []byte("def test_b():\n    pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	sel := selectionInput{Files: []string{a, b}, Selectors: []selector{{path: b, name: "test_b"}}}
	runTests(context.Background(), []string{a}, tester.DefaultOptions(), sel, &tester.TextReporter{}, &out, &errb)
	if strings.Contains(errb.String(), "no test") {
		t.Errorf("stderr = %q", errb.String())
	}
}

// Discovered and reported paths can be spelled differently, and a file that
// could not be loaded did not run.
func TestAllRan(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	broken := tester.FileResult{Path: "b.star", Tests: []tester.TestResult{{Name: "b.star", Error: &loadError{file: "b.star", err: errors.New("load failed")}}}}
	if fileErrorOf(broken) == nil {
		t.Fatal("precondition: b.star has no file error")
	}
	result := &tester.RunResult{Files: []tester.FileResult{{Path: filepath.Join(wd, "a.star")}, broken, {Path: "c.star"}}}
	for _, tc := range []struct {
		files []string
		want  bool
	}{
		{nil, true},
		{[]string{"a.star"}, true},
		{[]string{"./a.star", filepath.Join(wd, "c.star")}, true},
		{[]string{"a.star", "b.star"}, false},
		{[]string{"a.star", "missing.star"}, false},
	} {
		if got := allRan(result, tc.files); got != tc.want {
			t.Errorf("allRan(%q) = %v, want %v", tc.files, got, tc.want)
		}
	}
}

func BenchmarkCheckSelection(b *testing.B) {
	for _, n := range []int{250, 1000, 4000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			in := selectionInput{Selectors: []selector{{path: "tests", name: "test_last"}}}
			result := &tester.RunResult{}
			for i := range n {
				path := filepath.Join("tests", fmt.Sprintf("test_%05d.star", i))
				in.Files = append(in.Files, path)
				result.Files = append(result.Files, tester.FileResult{Path: path, Tests: []tester.TestResult{{Name: "test_a", Passed: true}}})
			}
			result.Files[n-1].Tests[0].Name = "test_last"
			for b.Loop() {
				if problems, _ := checkSelection(result, in); len(problems) != 0 {
					b.Fatal(problems)
				}
			}
		})
	}
}
