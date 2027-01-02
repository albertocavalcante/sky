package skytest

import (
	"strings"
	"testing"
)

func TestRun_Version(t *testing.T) {
	stdout, _ := mustPassSkytest(t, "-version")

	if len(stdout) == 0 {
		t.Error("RunWithIO(-version) produced no output")
	}
}

func TestRun_Help(t *testing.T) {
	mustPassSkytest(t, "-help")
}

func TestUTF8BOM(t *testing.T) {
	path := writeTempStarFile(
		t,
		"bom_test.star",
		"\xef\xbb\xbfdef test_ok():\n    assert.eq(\"\ufeff\", \"\ufeff\")\n",
	)

	mustPassSkytest(t, path)
}

func TestRun_PassingTests(t *testing.T) {
	file := writeTempStarFile(t, "test_math.star", `def test_addition():
    assert.eq(1 + 1, 2)

def test_subtraction():
    assert.eq(5 - 3, 2)

def test_multiplication():
    assert.eq(3 * 4, 12)
`)

	mustPassSkytest(t, file)
}

func TestRun_FailingTests(t *testing.T) {
	file := writeTempStarFile(t, "test_fail.star", `def test_will_fail():
    assert.eq(1, 2)
`)

	mustFailSkytest(t, file)
}

func TestRun_MixedTests(t *testing.T) {
	file := writeTempStarFile(t, "test_mixed.star", `def test_pass():
    assert.eq(1, 1)

def test_fail():
    assert.eq(1, 2)
`)

	// Should fail because one test fails.
	mustFailSkytest(t, file)
}

func TestRun_TestWithSetup(t *testing.T) {
	t.Run("setup runs before each test", func(t *testing.T) {
		file := writeTempStarFile(t, "test_setup.star", `def setup():
    print("setup_ran")

def test_basic():
    assert.eq(1 + 1, 2)

def test_another():
    assert.eq(2 * 3, 6)
`)

		stdout, _ := mustPassSkytest(t, "-v", file)

		if got := strings.Count(stdout, "setup_ran"); got != 2 {
			t.Errorf("setup ran %d times, want 2\nstdout:\n%s", got, stdout)
		}
	})

	t.Run("failing setup fails tests", func(t *testing.T) {
		file := writeTempStarFile(t, "test_setup_fail.star", `def setup():
    fail("setup boom")

def test_basic():
    assert.eq(1, 1)
`)

		_, stdout, _ := mustFailSkytest(t, file)

		requireOutputContains(t, "stdout", stdout, "setup boom")
	})
}

func TestRun_MultipleTestFiles(t *testing.T) {
	dir := t.TempDir()
	file1 := writeStarFile(t, dir, "test_a.star", `def test_a():
    assert.eq(1, 1)
`)
	file2 := writeStarFile(t, dir, "test_b.star", `def test_b():
    assert.eq(2, 2)
`)

	mustPassSkytest(t, file1, file2)
}

func TestRun_TestDirectory(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"test_a.star": `def test_a():
    assert.eq(1, 1)
`,
		"test_b.star": `def test_b():
    assert.eq(2, 2)
`,
	})

	mustPassSkytest(t, dir)
}

func TestRun_MultipleTestFunctions(t *testing.T) {
	file := writeTempStarFile(t, "test_multiple.star", `def test_foo():
    assert.eq(1, 1)

def test_bar():
    assert.eq(2, 2)

def test_baz():
    assert.eq(3, 3)
`)

	mustPassSkytest(t, file)
}

func TestRun_VerboseOutput(t *testing.T) {
	file := writeTempStarFile(t, "test_verbose.star", `def test_one():
    assert.eq(1, 1)
`)

	stdout, stderr := mustPassSkytest(t, "-v", file)

	if len(stdout+stderr) == 0 {
		t.Error("RunWithIO(-v) produced no output")
	}
}

func TestRun_SyntaxError(t *testing.T) {
	file := writeTempStarFile(t, "test_bad.star", `def test_syntax(
    # missing closing paren
`)

	mustFailSkytest(t, file)
}

func TestRun_NonexistentFile(t *testing.T) {
	mustFailSkytest(t, "/nonexistent/test.star")
}

func TestRun_NoTestFunctions(t *testing.T) {
	file := writeTempStarFile(t, "not_tests.star", `def helper():
    return 42

x = helper()
`)

	// File with no test functions should pass (no tests to fail).
	mustPassSkytest(t, file)
}
