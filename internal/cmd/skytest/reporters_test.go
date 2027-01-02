package skytest

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun_MarkdownOutput(t *testing.T) {
	file := writeTempStarFile(t, "test_markdown.star", `def test_passing():
    assert.eq(1, 1)

def test_another_passing():
    assert.eq("a", "a")

def test_failing():
    assert.eq(1, 2, "expected 1 to equal 2")
`)

	stdout, _ := mustExitSkytest(t, exitFailed, "-markdown", file)

	requireOutputContains(
		t,
		"stdout",
		stdout,
		"## Test Results",
		"| Status | Count |",
		"✓ Passed",
		"✗ Failed",
		"### Failed Tests",
		"<details>",
		"test_failing",
		"expected 1 to equal 2",
	)
}

func TestRun_MarkdownWithSkipped(t *testing.T) {
	file := writeTempStarFile(t, "test_markdown_skip.star", `__test_meta__ = {
    "test_skipped": {"skip": "Feature not ready"},
}

def test_passing():
    assert.eq(1, 1)

def test_skipped():
    assert.true(False)
`)

	stdout, _ := mustPassSkytest(t, "-markdown", file)

	requireOutputContains(t, "stdout", stdout, "### Skipped Tests", "Feature not ready")
}

func TestRun_MarkdownAllPass(t *testing.T) {
	file := writeTempStarFile(t, "test_markdown_pass.star", `def test_one():
    assert.eq(1, 1)

def test_two():
    assert.eq(2, 2)
`)

	stdout, _ := mustPassSkytest(t, "-markdown", file)

	requireOutputNotContains(t, "stdout", stdout, "### Failed Tests", "### Skipped Tests")
}

func TestRun_JUnitWithCoverage(t *testing.T) {
	dir := t.TempDir()
	file := writeStarFile(t, dir, "test_combined.star", `def test_combined():
    assert.eq(1 + 1, 2)
`)
	coverageFile := filepath.Join(dir, "coverage.json")

	stdout, _ := mustPassSkytest(
		t,
		"-junit",
		"--coverage",
		"--coverprofile="+coverageFile,
		file,
	)

	requireOutputContains(t, "stdout", stdout, "<?xml", "<testsuites", "test_combined")
	if _, err := os.Stat(coverageFile); os.IsNotExist(err) {
		t.Errorf("expected coverage file to be created: %s", coverageFile)
	}
}

func TestWatchRejectsSingleDocumentReporters(t *testing.T) {
	for _, format := range []string{"json", "junit", "markdown"} {
		t.Run(format, func(t *testing.T) {
			stdout, stderr := mustExitSkytest(
				t,
				exitError,
				"--watch",
				"--"+format,
				"nonexistent_test.star",
			)

			if len(stdout) != 0 {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			requireOutputContains(t, "stderr", stderr, "--watch", "--"+format, "without --watch")
		})
	}
}

// failOnSubstringWriter writes normally until a chunk contains trigger,
// then returns err for that write and all subsequent writes.
type failOnSubstringWriter struct {
	buf     bytes.Buffer
	trigger string
	err     error
	failed  bool
}

func (w *failOnSubstringWriter) Write(p []byte) (int, error) {
	if w.failed || (w.trigger != "" && strings.Contains(string(p), w.trigger)) {
		w.failed = true
		return 0, w.err
	}
	return w.buf.Write(p)
}

func TestRun_ReportSummaryWriteError(t *testing.T) {
	file := writeTempStarFile(t, "test_summary_err.star", `def test_ok():
    assert.eq(1, 1)
`)
	writeErr := errors.New("broken pipe")

	cases := []struct {
		name    string
		args    []string
		trigger string
	}{
		{
			name:    "text",
			args:    []string{file},
			trigger: "Results:",
		},
		{
			name:    "github",
			args:    []string{"-github", file},
			trigger: "tests passed",
		},
		{
			name: "json",
			args: []string{"-json", file},
		},
		{
			name: "junit",
			args: []string{"-junit", file},
		},
		{
			name: "markdown",
			args: []string{"-markdown", file},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Call run directly (without cli.Report) to verify ReportSummary error propagation.
			var stderr bytes.Buffer
			stdout := &failOnSubstringWriter{
				trigger: tc.trigger,
				err:     writeErr,
				failed:  tc.trigger == "",
			}

			code := run(context.Background(), tc.args, stdout, &stderr)
			if code != exitError {
				t.Fatalf("run(%v) = %d, want %d\nstderr:\n%s", tc.args, code, exitError, stderr.String())
			}
			requireOutputContains(t, "stderr", stderr.String(), "reporting summary", writeErr.Error())
		})
	}
}
