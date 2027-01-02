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
		{"unknown name alongside plain file", []string{file, file + "::nonexistent"}, `no test named "nonexistent"`},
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

func TestRun_PlainPathKeepsAllItsTests(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	const src = "def test_one():\n    pass\ndef test_two():\n    assert.eq(1, 2)\n"
	if err := os.Mkdir("sub", 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join("sub", "b_test.star")
	for _, file := range []string{"a_test.star", nested, "other.star"} {
		if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const one = "a_test.star::test_one"
	for _, tc := range []struct {
		name string
		args []string
		exit int
		want string
	}{
		{"directory first", []string{".", one}, exitFailed, "1 passed, 1 failed, 2 total"},
		{"selector first", []string{one, "."}, exitFailed, "1 passed, 1 failed, 2 total"},
		{"same file", []string{one, "./a_test.star"}, exitFailed, "1 passed, 1 failed, 2 total"},
		{"absolute path", []string{one, filepath.Join(dir, "a_test.star")}, exitFailed, "1 passed, 1 failed, 2 total"},
		{"glob", []string{"*_test.star", one}, exitFailed, "1 passed, 1 failed, 2 total"},
		{"directory selector", []string{"::test_one", "a_test.star"}, exitFailed, "1 passed, 1 failed, 2 total"},
		{"selector alone", []string{one}, exitOK, "1 passed, 0 failed, 1 total"},
		{"filter", []string{"-k", "one", ".", one}, exitOK, "1 passed, 0 failed, 1 total"},
		{"outside pattern", []string{".", "other.star::test_one"}, exitFailed, "2 passed, 1 failed, 3 total"},
		{"parallel shallow", []string{"-j", "2", ".", nested + "::test_one"}, exitFailed, "2 passed, 1 failed, 3 total"},
		{"parallel recursive", []string{"-j", "2", "-r", ".", nested + "::test_one"}, exitFailed, "2 passed, 2 failed, 4 total"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runSkytest(t, tc.args...)
			if code != tc.exit || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want %d and %q\n%s%s", code, tc.exit, tc.want, out, stderr)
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

func TestRun_ExplainsEmptyCustomPrefix(t *testing.T) {
	parent := t.TempDir()
	config := filepath.Join(parent, "sky.toml")
	if err := os.WriteFile(config, []byte("[test]\nprefix = \"spec_\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(parent, "hello")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(child)
	if err := os.WriteFile("hello_test.star", []byte(selectionTestFile), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runSkytest(t)
	if code != exitOK || !strings.Contains(out, "0 total") || !strings.Contains(stderr, `"spec_"`) ||
		!strings.Contains(stderr, "sky.toml") || !strings.Contains(stderr, "-prefix test_") {
		t.Fatalf("inherited prefix: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = runSkytest(t, "-prefix", "test_")
	if code != exitOK || !strings.Contains(out, "2 passed") || stderr != "" {
		t.Fatalf("override: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	code, _, stderr = runSkytest(t, "-prefix", "check_")
	if code != exitOK || !strings.Contains(stderr, `"check_"`) || strings.Contains(stderr, "sky.toml") {
		t.Fatalf("explicit prefix: exit=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runSkytest(t, "-allow-empty", "-k", "missing")
	if code != exitOK || !strings.Contains(stderr, "allowed by -allow-empty") || strings.Contains(stderr, "prefix") {
		t.Fatalf("empty shard: exit=%d stderr=%q", code, stderr)
	}
}

func TestRun_EmptyDirectoryIsAnError(t *testing.T) {
	code, _, stderr := runSkytest(t, t.TempDir())
	if code != exitError || !strings.Contains(stderr, "no test files found") {
		t.Errorf("exit = %d, stderr = %q; want %d and 'no test files found'", code, stderr, exitError)
	}
}

// A path without test files must not hide behind one that has some.
func TestRun_EveryPathNeedsTestFiles(t *testing.T) {
	dir, _ := writeSelectionFile(t)
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join("integration", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("integration", "deep", "deep_test.star"), []byte(selectionTestFile), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string // in stderr; empty: stderr must be empty
	}{
		{"directory", []string{".", "integration"}, exitError, "no test files found in integration; only the directory itself was searched, use -r"},
		{"first path", []string{"integration", "."}, exitError, "no test files found in integration"},
		{"glob", []string{".", "nothing*.star"}, exitError, "no test files found in nothing*.star"},
		{"with a selector", []string{"test_sel.star::test_one", "integration"}, exitError, "no test files found in integration"},
		{"allowed", []string{"-allow-empty", ".", "integration"}, exitOK, "(allowed by -allow-empty)"},
		{"recursive", []string{"-r", ".", "integration"}, exitOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runSkytest(t, tc.args...)
			if code != tc.code || !strings.Contains(stderr, tc.want) || tc.want == "" && stderr != "" {
				t.Errorf("exit = %d, want %d; stderr = %q, want %q", code, tc.code, stderr, tc.want)
			}
			if !strings.Contains(stdout, "passed") {
				t.Errorf("the other tests did not run:\n%s", stdout)
			}
		})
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
	if len(sels) != 4 || sels[1] != (selector{path: "dir"}) || sels[2] != (selector{".", "t2"}) {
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

func TestWatchRefreshesSelection(t *testing.T) {
	dir, first := writeSelectionFile(t)
	t.Chdir(dir)
	sel := selectionInput{Selectors: []selector{{path: ".", name: "test_one"}, {path: "extra*.star"}}}
	var out, stderr bytes.Buffer
	loop := watchLoop{
		affectedOnly: true,
		files: func() []string {
			files, err := sel.discover(nil)
			if err != nil {
				t.Fatal(err)
			}
			return files
		},
		exists:  func(string) bool { return true },
		refresh: func(...string) error { return nil },
		run: func(files []string) {
			runTests(t.Context(), files, tester.DefaultOptions(), sel, &tester.TextReporter{}, &out, &stderr)
		},
		stderr: &stderr,
	}
	extra := filepath.Join(dir, "extra_test.star")
	check := func(want string) {
		t.Helper()
		out.Reset()
		loop.rerun(t.Context(), []tester.WatchEvent{changed(first, first, extra)})
		if !strings.Contains(out.String(), want) || strings.Contains(stderr.String(), "skytest:") {
			t.Fatalf("want %s, got %s\n%s", want, &out, &stderr)
		}
	}
	check("1 passed")
	if err := os.WriteFile(extra, []byte(selectionTestFile), 0o644); err != nil {
		t.Fatal(err)
	}
	check("3 passed")
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	check("1 passed")
}

func TestRunTests_WatchReportsBadSelection(t *testing.T) {
	_, file := writeSelectionFile(t)
	var out, errb bytes.Buffer
	sel := selectionInput{Selectors: []selector{{path: file, name: "nope"}}}
	if _, err := sel.discover(nil); err != nil {
		t.Fatal(err)
	}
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
	result := &tester.RunResult{Files: []tester.FileResult{{Path: "a_test.star", Tests: []tester.TestResult{{Name: "test_a", Passed: true}}}}}
	sel := selectionInput{Selectors: []selector{{path: "a_test.star"}, {path: "b_test.star", name: "test_b"}}}
	if _, err := sel.discover(nil); err != nil {
		t.Fatal(err)
	}
	problems, _ := checkSelection(result, sel)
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
	sel := selectionInput{Selectors: []selector{{path: a}, {path: b, name: "test_b"}}}
	if _, err := sel.discover(nil); err != nil {
		t.Fatal(err)
	}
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
			in := selectionInput{Selectors: []selector{{path: "tests", name: "test_last"}}, Matches: make(map[string][]string)}
			result := &tester.RunResult{}
			for i := range n {
				path := filepath.Join("tests", fmt.Sprintf("test_%05d.star", i))
				in.Matches["tests"] = append(in.Matches["tests"], path)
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
