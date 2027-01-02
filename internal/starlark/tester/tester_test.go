package tester

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

func TestRunnerBasic(t *testing.T) {
	src := []byte(`
def test_addition():
    assert.eq(1 + 1, 2)

def test_string():
    assert.eq("hello" + " world", "hello world")

def helper_not_a_test():
    pass
`)

	runner := New(DefaultOptions())
	result, err := runner.RunFile("test.star", src)
	if err != nil {
		t.Fatalf("RunFile failed: %v", err)
	}

	if len(result.Tests) != 2 {
		t.Errorf("expected 2 tests, got %d", len(result.Tests))
	}

	passed, failed := result.Summary()
	if passed != 2 {
		t.Errorf("expected 2 passed, got %d", passed)
	}
	if failed != 0 {
		t.Errorf("expected 0 failed, got %d", failed)
	}
}

func TestRunnerFailingTest(t *testing.T) {
	src := []byte(`
def test_will_fail():
    assert.eq(1, 2, "numbers should match")
`)

	runner := New(DefaultOptions())
	result, err := runner.RunFile("test.star", src)
	if err != nil {
		t.Fatalf("RunFile failed: %v", err)
	}

	if len(result.Tests) != 1 {
		t.Errorf("expected 1 test, got %d", len(result.Tests))
	}

	if result.Tests[0].Passed {
		t.Error("expected test to fail")
	}

	if result.Tests[0].Error == nil {
		t.Error("expected error message")
	}
}

func TestRunnerSetupTeardown(t *testing.T) {
	// Note: Setup/teardown functions run but cannot modify frozen globals.
	// They're useful for actions that don't require mutable state,
	// or for future enhancements where we might support mutable test context.
	src := []byte(`
def setup():
    # Setup runs before each test
    pass

def teardown():
    # Teardown runs after each test
    pass

def test_first():
    assert.eq(1 + 1, 2)

def test_second():
    assert.eq("a" + "b", "ab")
`)

	runner := New(DefaultOptions())
	result, err := runner.RunFile("test.star", src)
	if err != nil {
		t.Fatalf("RunFile failed: %v", err)
	}

	if len(result.Tests) != 2 {
		t.Errorf("expected 2 tests, got %d", len(result.Tests))
	}

	// Both tests should pass
	passed, failed := result.Summary()
	if passed != 2 {
		t.Errorf("expected 2 passed, got %d (failed: %d)", passed, failed)
		for _, test := range result.Tests {
			if !test.Passed {
				t.Logf("  %s failed: %v", test.Name, test.Error)
			}
		}
	}
}

func TestRunnerCustomPrefix(t *testing.T) {
	src := []byte(`
def Test_uppercase():
    assert.true(True)

def test_lowercase():
    assert.true(True)
`)

	// Test with Go-style prefix
	opts := DefaultOptions()
	opts.TestPrefix = "Test_"
	runner := New(opts)

	result, err := runner.RunFile("test.star", src)
	if err != nil {
		t.Fatalf("RunFile failed: %v", err)
	}

	if len(result.Tests) != 1 {
		t.Errorf("expected 1 test with Test_ prefix, got %d", len(result.Tests))
	}

	if result.Tests[0].Name != "Test_uppercase" {
		t.Errorf("expected Test_uppercase, got %s", result.Tests[0].Name)
	}
}

func TestAssertEq(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantErr bool
	}{
		{
			name: "equal ints",
			src:  `assert.eq(1, 1)`,
		},
		{
			name: "equal strings",
			src:  `assert.eq("a", "a")`,
		},
		{
			name: "equal lists",
			src:  `assert.eq([1, 2], [1, 2])`,
		},
		{
			// The pinned Starlark runtime total-orders NaNs as equal. assert.eq
			// intentionally follows the language's == rather than Go float ==.
			name: "NaN follows Starlark equality",
			src:  `assert.true(float("nan") == float("nan")); assert.eq(float("nan"), float("nan"))`,
		},
		{
			name:    "unequal ints",
			src:     `assert.eq(1, 2)`,
			wantErr: true,
		},
		{
			name:    "custom message",
			src:     `assert.eq(1, 2, "custom error")`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fullSrc := []byte("def test_it():\n    " + tc.src)
			runner := New(DefaultOptions())
			result, err := runner.RunFile("test.star", fullSrc)
			if err != nil {
				t.Fatalf("RunFile failed: %v", err)
			}

			if tc.wantErr && result.Tests[0].Passed {
				t.Error("expected test to fail")
			}
			if !tc.wantErr && !result.Tests[0].Passed {
				t.Errorf("expected test to pass: %v", result.Tests[0].Error)
			}
		})
	}
}

func TestAssertContains(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantErr bool
	}{
		{
			name: "list contains",
			src:  `assert.contains([1, 2, 3], 2)`,
		},
		{
			name: "string contains",
			src:  `assert.contains("hello world", "world")`,
		},
		{
			name: "dict contains key",
			src:  `assert.contains({"a": 1}, "a")`,
		},
		{
			name:    "list not contains",
			src:     `assert.contains([1, 2, 3], 4)`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fullSrc := []byte("def test_it():\n    " + tc.src)
			runner := New(DefaultOptions())
			result, err := runner.RunFile("test.star", fullSrc)
			if err != nil {
				t.Fatalf("RunFile failed: %v", err)
			}

			if tc.wantErr && result.Tests[0].Passed {
				t.Error("expected test to fail")
			}
			if !tc.wantErr && !result.Tests[0].Passed {
				t.Errorf("expected test to pass: %v", result.Tests[0].Error)
			}
		})
	}
}

func TestAssertFails(t *testing.T) {
	src := []byte(`
def failing_func():
    fail("expected error")

def test_fails():
    assert.fails(failing_func)

def test_fails_with_pattern():
    assert.fails(failing_func, "expected")
`)

	runner := New(DefaultOptions())
	result, err := runner.RunFile("test.star", src)
	if err != nil {
		t.Fatalf("RunFile failed: %v", err)
	}

	passed, _ := result.Summary()
	if passed != 2 {
		t.Errorf("expected 2 passed, got %d", passed)
		for _, test := range result.Tests {
			if !test.Passed {
				t.Logf("  %s: %v", test.Name, test.Error)
			}
		}
	}
}

func TestDiscoverTests(t *testing.T) {
	src := []byte(`
def test_a():
    pass

def test_b():
    pass

def helper():
    pass

def Test_c():
    pass
`)

	tests, err := DiscoverTests("test.star", src, "test_")
	if err != nil {
		t.Fatalf("DiscoverTests failed: %v", err)
	}

	if len(tests) != 2 {
		t.Errorf("expected 2 tests, got %d: %v", len(tests), tests)
	}

	// Should be sorted
	if tests[0] != "test_a" || tests[1] != "test_b" {
		t.Errorf("unexpected tests: %v", tests)
	}
}

func TestDiscoveryFunctions(t *testing.T) {
	t.Run("IsTestFile", func(t *testing.T) {
		tests := []struct {
			filename string
			want     bool
		}{
			{"foo_test.star", true},
			{"test_foo.star", true},
			{"foo.star", false},
			{"test.star", false},
		}

		for _, tc := range tests {
			got := IsTestFile(tc.filename, nil)
			if got != tc.want {
				t.Errorf("IsTestFile(%q) = %v, want %v", tc.filename, got, tc.want)
			}
		}
	})

	t.Run("ClassifyPath", func(t *testing.T) {
		if ClassifyPath("*.star") != "glob" {
			t.Error("expected glob classification")
		}
		if ClassifyPath("file.star") != "file" {
			t.Error("expected file classification")
		}
	})
}

func TestTextReporter(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File: "test.star",
				Tests: []TestResult{
					{Name: "test_pass", Passed: true},
					{Name: "test_fail", Passed: false, Error: &testError{msg: "assertion failed"}},
				},
			},
		},
	}

	reporter := &TextReporter{Verbose: false}
	var buf strings.Builder

	if err := reporter.Report(&buf, &result.Files[0]); err != nil {
		t.Fatalf("Report() error = %v", err)
	}
	output := buf.String()

	if !strings.Contains(output, "PASS") {
		t.Error("expected PASS in output")
	}
	if !strings.Contains(output, "FAIL") {
		t.Error("expected FAIL in output")
	}
}

func TestMarkdownReporter(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File: "math_test.star",
				Tests: []TestResult{
					{Name: "test_addition", Passed: true},
					{Name: "test_subtraction", Passed: true},
					{Name: "test_divide", Passed: false, Error: &testError{msg: "assertion failed: eq(None, 5)\n  at math_test.star:15"}},
					{Name: "test_skipped", Passed: true, Skipped: true, SkipReason: "Not implemented yet"},
				},
			},
		},
	}

	reporter := &MarkdownReporter{}
	var buf strings.Builder

	// Report accumulates results
	if err := reporter.Report(&buf, &result.Files[0]); err != nil {
		t.Fatalf("Report() error = %v", err)
	}

	// ReportSummary generates the markdown
	if err := reporter.ReportSummary(&buf, result); err != nil {
		t.Fatalf("ReportSummary() error = %v", err)
	}
	output := buf.String()

	// Check header
	if !strings.Contains(output, "## Test Results") {
		t.Error("expected markdown header")
	}

	// Check summary counts
	if !strings.Contains(output, "| ✓ Passed | 2 |") {
		t.Error("expected 2 passed tests in summary")
	}
	if !strings.Contains(output, "| ✗ Failed | 1 |") {
		t.Error("expected 1 failed test in summary")
	}
	if !strings.Contains(output, "| - Skipped | 1 |") {
		t.Error("expected 1 skipped test in summary")
	}

	// Check failed test details section
	if !strings.Contains(output, "### Failed Tests") {
		t.Error("expected Failed Tests section")
	}
	if !strings.Contains(output, "<details>") {
		t.Error("expected collapsible details")
	}
	if !strings.Contains(output, "math_test.star::test_divide") {
		t.Error("expected failed test name in details")
	}

	// Check skipped test section
	if !strings.Contains(output, "### Skipped Tests") {
		t.Error("expected Skipped Tests section")
	}
	if !strings.Contains(output, "Not implemented yet") {
		t.Error("expected skip reason")
	}
}

func TestMarkdownReporterNoFailures(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File: "test.star",
				Tests: []TestResult{
					{Name: "test_pass", Passed: true},
				},
			},
		},
	}

	reporter := &MarkdownReporter{}
	var buf strings.Builder

	if err := reporter.Report(&buf, &result.Files[0]); err != nil {
		t.Fatalf("Report() error = %v", err)
	}
	if err := reporter.ReportSummary(&buf, result); err != nil {
		t.Fatalf("ReportSummary() error = %v", err)
	}
	output := buf.String()

	// Should not have failed tests section
	if strings.Contains(output, "### Failed Tests") {
		t.Error("should not have Failed Tests section when no failures")
	}

	// Should not have skipped tests section
	if strings.Contains(output, "### Skipped Tests") {
		t.Error("should not have Skipped Tests section when no skips")
	}
}

type testError struct {
	msg string
}

func (e *testError) Error() string {
	return e.msg
}

func TestGitHubReporter(t *testing.T) {
	t.Setenv("GITHUB_WORKSPACE", "")
	result := &RunResult{
		Files: []FileResult{
			{
				File: "math_test.star",
				Tests: []TestResult{
					{Name: "test_addition", Passed: true},
					{Name: "test_subtraction", Passed: true},
					{Name: "test_divide", Passed: false, Error: syntax.Error{Pos: syntax.MakePosition(new("math_test.star"), 15, 5), Msg: "assertion failed: eq(None, 5)"}},
					{Name: "test_skipped", Passed: true, Skipped: true, SkipReason: "Not implemented yet"},
				},
			},
		},
	}

	reporter := &GitHubReporter{}
	var buf strings.Builder

	// Report outputs workflow commands
	if err := reporter.Report(&buf, &result.Files[0]); err != nil {
		t.Fatalf("Report() error = %v", err)
	}
	output := buf.String()

	// Check group commands
	if !strings.Contains(output, "::group::math_test.star") {
		t.Error("expected ::group:: command for file")
	}
	if !strings.Contains(output, "::endgroup::") {
		t.Error("expected ::endgroup:: command")
	}

	// Check error annotation for failed test
	if !strings.Contains(output, "::error file=math_test.star,line=15,title=Test Failed::") {
		t.Error("expected ::error annotation with file and line")
	}

	// Check notice for skipped test
	if !strings.Contains(output, "::notice file=math_test.star,title=Skipped::test_skipped") {
		t.Error("expected ::notice annotation for skipped test")
	}

	// Check standard output lines
	if !strings.Contains(output, "PASS  test_addition") {
		t.Error("expected PASS output")
	}
	if !strings.Contains(output, "FAIL  test_divide") {
		t.Error("expected FAIL output")
	}
	if !strings.Contains(output, "SKIP  test_skipped") {
		t.Error("expected SKIP output")
	}

	// Test summary
	buf.Reset()
	if err := reporter.ReportSummary(&buf, result); err != nil {
		t.Fatalf("ReportSummary() error = %v", err)
	}
	summary := buf.String()

	if !strings.Contains(summary, "✗") {
		t.Error("expected failure indicator in summary")
	}
	if !strings.Contains(summary, "1/3 tests failed") {
		t.Error("expected failure count in summary")
	}
}

func TestGitHubReporterAllPassed(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File: "test.star",
				Tests: []TestResult{
					{Name: "test_pass", Passed: true},
					{Name: "test_pass2", Passed: true},
				},
			},
		},
	}

	reporter := &GitHubReporter{}
	var buf strings.Builder

	if err := reporter.ReportSummary(&buf, result); err != nil {
		t.Fatalf("ReportSummary() error = %v", err)
	}
	summary := buf.String()

	if !strings.Contains(summary, "✓") {
		t.Error("expected success indicator in summary")
	}
	if !strings.Contains(summary, "2 tests passed") {
		t.Error("expected pass count in summary")
	}
	if strings.Contains(summary, "\x1b[") {
		t.Errorf("non-TTY writer should not emit ANSI color codes, got %q", summary)
	}
}

func TestFormatStatusMarkRespectsNonTTYAndNoColor(t *testing.T) {
	var buf strings.Builder
	if got := formatStatusMark(&buf, "✓", "32"); got != "✓" {
		t.Errorf("non-TTY formatStatusMark = %q, want %q", got, "✓")
	}
	t.Setenv("NO_COLOR", "1")
	if useTerminalColor(os.Stdout) {
		t.Error("useTerminalColor should be false when NO_COLOR is set")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("SKY_NO_COLOR", "1")
	if useTerminalColor(os.Stdout) {
		t.Error("useTerminalColor should be false when SKY_NO_COLOR=1")
	}
	t.Setenv("SKY_NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if useTerminalColor(os.Stdout) {
		t.Error("useTerminalColor should be false when TERM=dumb")
	}
}

func TestGitHubReporterXPass(t *testing.T) {
	result := &RunResult{
		Files: []FileResult{
			{
				File: "test.star",
				Tests: []TestResult{
					{Name: "test_xpass", Passed: false, XFail: true, XPass: true},
				},
			},
		},
	}

	reporter := &GitHubReporter{}
	var buf strings.Builder

	if err := reporter.Report(&buf, &result.Files[0]); err != nil {
		t.Fatalf("Report() error = %v", err)
	}
	output := buf.String()

	// XPASS should generate an error annotation
	if !strings.Contains(output, "::error") {
		t.Error("expected ::error annotation for XPASS")
	}
	if !strings.Contains(output, "Unexpected Pass") {
		t.Error("expected 'Unexpected Pass' in XPASS error")
	}
	if !strings.Contains(output, "XPASS") {
		t.Error("expected XPASS output")
	}
}

func TestErrorLocation(t *testing.T) {
	run := func(name, src string) error {
		_, err := starlark.ExecFileOptions(&syntax.FileOptions{}, &starlark.Thread{}, name, src, nil)
		if err == nil {
			t.Fatalf("%s: expected an error", name)
		}
		return err
	}
	pos := syntax.MakePosition(new("BUCK"), 7, 2)

	tests := []struct {
		name string
		err  error
		file string
		line int
	}{
		{"failed call", run("a_test.star", "\nfail('no')\n"), "a_test.star", 2},
		{"syntax error", run("a_test.star", "x = 1\ny = )\n"), "a_test.star", 2},
		{"undefined name", run("a_test.star", "x = 1\ny = zz\n"), "a_test.star", 2},
		{"single resolver error", resolve.Error{Pos: pos, Msg: "undefined: x"}, "BUCK", 7},
		{"any file name", run(`C:\repo\copy.bara.sky`, "\n\n)\n"), `C:\repo\copy.bara.sky`, 3},
		{"another file", run("conftest.star", "x = 1\n\ny = zz\n"), "conftest.star", 3},
		{"no position", errors.New("no location"), "default.star", 0},
		{"no error", nil, "default.star", 0},
		// Only the position counts. A message can name any file.
		{"location at the start of a message", errors.New("other.star:15:5: no"), "default.star", 0},
		{"location at the end of a message", errors.New("stopped at other.star:99"), "default.star", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			errs := []error{tc.err}
			if tc.err != nil {
				errs = append(errs, fmt.Errorf("a_test.star: executing a_test.star: %w", tc.err))
			}
			for _, err := range errs {
				if file, line := errorLocation("default.star", err); file != tc.file || line != tc.line {
					t.Errorf("%v: got %s:%d, want %s:%d", err, file, line, tc.file, tc.line)
				}
			}
		})
	}
}

func TestEscapeGitHubMessage(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"simple", "simple"},
		{"line1\nline2", "line1%0Aline2"},
		{"with%percent", "with%25percent"},
		{"with\r\n", "with%0D%0A"},
	}

	for _, tc := range tests {
		got := escapeGitHubMessage(tc.input)
		if got != tc.expected {
			t.Errorf("escapeGitHubMessage(%q) = %q, want %q", tc.input, got, tc.expected)
		}
	}
}

func TestEscapeGitHubValue(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"simple", "simple"},
		{"file:line", "file%3Aline"},
		{"a,b,c", "a%2Cb%2Cc"},
		{"path/to/file.star", "path/to/file.star"},
	}

	for _, tc := range tests {
		got := escapeGitHubValue(tc.input)
		if got != tc.expected {
			t.Errorf("escapeGitHubValue(%q) = %q, want %q", tc.input, got, tc.expected)
		}
	}
}
