package skytest

import (
	"os"
	"path/filepath"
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
