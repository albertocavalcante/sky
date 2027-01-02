package skytest

import (
	"strings"
	"testing"
)

// Prelude System (--prelude flag) tests.

func TestRun_PreludeBasic(t *testing.T) {
	dir := t.TempDir()
	preludeFile := writeStarFile(t, dir, "helpers.star", `def add_one(x):
    return x + 1

SHARED_VALUE = 42
`)
	testFile := writeStarFile(t, dir, "test_with_prelude.star", `def test_uses_helper():
    # add_one and SHARED_VALUE come from prelude
    assert.eq(add_one(1), 2)
    assert.eq(SHARED_VALUE, 42)
`)

	mustPassSkytest(t, "--prelude", preludeFile, testFile)
}

func TestRun_PreludeMultiple(t *testing.T) {
	dir := t.TempDir()
	prelude1 := writeStarFile(t, dir, "prelude1.star", "PRELUDE1_VALUE = 10\n")
	prelude2 := writeStarFile(t, dir, "prelude2.star", "PRELUDE2_VALUE = 20\n")
	testFile := writeStarFile(t, dir, "test_multi_prelude.star", `def test_uses_both_preludes():
    assert.eq(PRELUDE1_VALUE, 10)
    assert.eq(PRELUDE2_VALUE, 20)
`)

	mustPassSkytest(t, "--prelude", prelude1, "--prelude", prelude2, testFile)
}

func TestRun_PreludeNotFound(t *testing.T) {
	testFile := writeTempStarFile(t, "test_simple.star", `def test_pass():
    assert.eq(1, 1)
`)

	mustFailSkytest(t, "--prelude", "/nonexistent/prelude.star", testFile)
}

// Test Timeouts (--timeout flag) tests.

func TestRun_TimeoutBasic(t *testing.T) {
	file := writeTempStarFile(t, "test_fast.star", `def test_fast():
    assert.eq(1, 1)
`)

	mustPassSkytest(t, "--timeout", "10s", file)
}

func TestRun_TimeoutZeroDisables(t *testing.T) {
	file := writeTempStarFile(t, "test_no_timeout.star", `def test_no_timeout():
    assert.eq(1, 1)
`)

	mustPassSkytest(t, "--timeout", "0", file)
}

func TestRun_TimeoutExpired(t *testing.T) {
	file := writeTempStarFile(t, "test_slow.star", `def test_infinite_loop():
    x = 0
    for i in range(1000000000):  # Very long loop
        x = x + 1
    assert.eq(x, 0)  # Should never reach
`)

	_, stdout, stderr := mustFailSkytest(t, "--timeout", "100ms", file)

	combined := strings.ToLower(stdout + stderr)
	if !strings.Contains(combined, "timeout") && !strings.Contains(combined, "cancel") {
		t.Logf("output: %s", stdout+stderr)
	}
}

func TestNegativeTimeoutFlagsRejected(t *testing.T) {
	for _, arg := range []string{"-timeout=-1s", "-config-timeout=-1s"} {
		_, stderr := mustExitSkytest(t, exitError, arg)

		requireOutputContains(t, "stderr", stderr, "nonnegative")
	}
}

// Fail-Fast Mode (--bail / -x flag) tests.

func TestRun_BailOnFirstFailure(t *testing.T) {
	file := writeTempStarFile(t, "test_bail.star", `def test_aaa_fails():
    assert.eq(1, 2)  # Will fail

def test_bbb_should_not_run():
    assert.eq(1, 1)

def test_ccc_should_not_run():
    assert.eq(2, 2)
`)

	_, stdout, _ := mustFailSkytest(t, "--bail", "-v", file)

	requireOutputContains(t, "stdout", stdout, "test_aaa_fails")
}

func TestRun_BailShortFlag(t *testing.T) {
	file := writeTempStarFile(t, "test_bail_x.star", `def test_aaa_fails():
    assert.eq(1, 2)

def test_zzz_passes():
    assert.eq(1, 1)
`)

	_, stdout, _ := mustFailSkytest(t, "-v", "-x", file)

	requireOutputContains(t, "stdout", stdout, "test_aaa_fails")
	requireOutputNotContains(t, "stdout", stdout, "test_zzz_passes")
}

func TestRun_BailMultipleFiles(t *testing.T) {
	dir := t.TempDir()
	file1 := writeStarFile(t, dir, "test_a_fails.star", `def test_fail():
    assert.eq(1, 2)
`)
	file2 := writeStarFile(t, dir, "test_b_passes.star", `def test_pass():
    assert.eq(1, 1)
`)

	_, stdout, _ := mustFailSkytest(t, "-v", "--bail", file1, file2)

	requireOutputContains(t, "stdout", stdout, "test_fail")
	requireOutputNotContains(t, "stdout", stdout, "test_pass")
}

func TestRun_NoBailRunsAll(t *testing.T) {
	file := writeTempStarFile(t, "test_no_bail.star", `def test_aaa_fails():
    assert.eq(1, 2)  # Will fail

def test_bbb_passes():
    assert.eq(1, 1)
`)

	// Without --bail, all tests should run.
	_, stdout, _ := mustFailSkytest(t, "-v", file)

	requireOutputContains(t, "stdout", stdout, "test_aaa_fails", "test_bbb_passes")
}
