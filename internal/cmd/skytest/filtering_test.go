package skytest

import (
	"strings"
	"testing"
)

// Test Filtering (-k flag and :: selector) tests.

func TestRun_FilterByName(t *testing.T) {
	file := writeTempStarFile(t, "test_filter.star", `def test_parse_basic():
    assert.eq(1, 1)

def test_parse_advanced():
    assert.eq(2, 2)

def test_other_feature():
    assert.eq(3, 3)

def test_unrelated():
    assert.eq(4, 4)
`)

	stdout, _ := mustPassSkytest(t, "-k", "parse", "-v", file)

	requireOutputContains(t, "stdout", stdout, "test_parse_basic", "test_parse_advanced")
	if strings.Contains(stdout, "test_other_feature") && !strings.Contains(stdout, "skipped") {
		t.Errorf("expected test_other_feature to be skipped or not shown\nstdout:\n%s", stdout)
	}
}

func TestRun_FilterWithNot(t *testing.T) {
	file := writeTempStarFile(t, "test_filter_not.star", `def test_fast_unit():
    assert.eq(1, 1)

def test_slow_integration():
    assert.eq(2, 2)

def test_fast_other():
    assert.eq(3, 3)
`)

	stdout, _ := mustPassSkytest(t, "-k", "not slow", "-v", file)

	requireOutputContains(t, "stdout", stdout, "test_fast_unit", "test_fast_other")
}

func TestRun_FilterSpecificTest(t *testing.T) {
	file := writeTempStarFile(t, "test_specific.star", `def test_one():
    assert.eq(1, 1)

def test_two():
    assert.eq(2, 2)

def test_three():
    assert.eq(3, 3)
`)

	// Use :: syntax to select a specific test.
	stdout, _ := mustPassSkytest(t, "-v", file+"::test_two")

	requireOutputContains(t, "stdout", stdout, "test_two")
}

// Test Markers (__test_meta__ skip, xfail, -m flag) tests.

func TestRun_MarkSkip(t *testing.T) {
	file := writeTempStarFile(t, "test_mark_skip.star", `def test_should_be_skipped():
    assert.eq(1, 2)  # Would fail if run

def test_should_run():
    assert.eq(1, 1)

__test_meta__ = {
    "test_should_be_skipped": {"skip": True},
}
`)

	stdout, _ := mustPassSkytest(t, "-v", file)

	requireOutputContains(t, "stdout", stdout, "SKIP", "test_should_be_skipped", "test_should_run")
}

func TestRun_MarkSkipWithReason(t *testing.T) {
	file := writeTempStarFile(t, "test_mark_skip_reason.star", `def test_not_implemented():
    assert.eq(1, 2)  # Would fail if run

def test_should_run():
    assert.eq(1, 1)

__test_meta__ = {
    "test_not_implemented": {"skip": "Feature not implemented yet"},
}
`)

	stdout, _ := mustPassSkytest(t, "-v", file)

	requireOutputContains(
		t,
		"stdout",
		stdout,
		"SKIP",
		"test_not_implemented",
		"Feature not implemented",
	)
}

func TestRun_MarkXfail(t *testing.T) {
	file := writeTempStarFile(t, "test_xfail.star", `def test_known_bug():
    # This test fails due to a known bug
    assert.eq(1, 2)

def test_should_run():
    assert.eq(1, 1)

__test_meta__ = {
    "test_known_bug": {"xfail": "Bug #123"},
}
`)

	stdout, _ := mustPassSkytest(t, "-v", file)

	requireOutputContains(t, "stdout", stdout, "XFAIL", "test_known_bug")
}

func TestRun_MarkXfailPasses(t *testing.T) {
	file := writeTempStarFile(t, "test_xfail_passes.star", `def test_bug_fixed():
    # Bug was fixed, test now passes unexpectedly
    assert.eq(1, 1)

__test_meta__ = {
    "test_bug_fixed": {"xfail": "Bug #123"},
}
`)

	// XPASS is a failure because the xfail test unexpectedly passed.
	_, stdout, _ := mustFailSkytest(t, "-v", file)

	requireOutputContains(t, "stdout", stdout, "XPASS", "test_bug_fixed")
}

func TestRun_MarkXfailDoesNotHideSetupFailure(t *testing.T) {
	file := writeTempStarFile(t, "test_xfail_setup.star", `def setup():
    fail("setup broke")

def test_known_bug():
    pass

__test_meta__ = {
    "test_known_bug": {"xfail": "Bug #123"},
}
`)

	stdout, _ := mustExitSkytest(t, exitFailed, file)

	requireOutputNotContains(t, "stdout", stdout, "XFAIL")
	requireOutputContains(t, "stdout", stdout, "setup broke")
}

func TestRun_MarkFilter(t *testing.T) {
	file := writeTempStarFile(t, "test_mark_filter.star", `def test_unit_fast():
    assert.eq(1, 1)

def test_slow_integration():
    assert.eq(2, 2)

def test_another_slow():
    assert.eq(3, 3)

__test_meta__ = {
    "test_slow_integration": {"markers": ["slow", "integration"]},
    "test_another_slow": {"markers": ["slow"]},
}
`)

	stdout, _ := mustPassSkytest(t, "-m", "slow", "-v", file)

	requireOutputContains(t, "stdout", stdout, "test_slow_integration", "test_another_slow")
	if strings.Contains(stdout, "PASS") && strings.Contains(stdout, "test_unit_fast") {
		t.Errorf("expected test_unit_fast to NOT be run with -m slow\nstdout:\n%s", stdout)
	}
}

func TestRun_MarkFilterNot(t *testing.T) {
	file := writeTempStarFile(t, "test_mark_filter_not.star", `def test_unit_fast():
    assert.eq(1, 1)

def test_slow_integration():
    assert.eq(2, 2)

def test_another_fast():
    assert.eq(3, 3)

__test_meta__ = {
    "test_slow_integration": {"markers": ["slow"]},
}
`)

	stdout, _ := mustPassSkytest(t, "-m", "not slow", "-v", file)

	requireOutputContains(t, "stdout", stdout, "test_unit_fast", "test_another_fast")
	if strings.Contains(stdout, "PASS") && strings.Contains(stdout, "test_slow_integration") {
		t.Errorf(
			"expected test_slow_integration to NOT be run with -m 'not slow'\nstdout:\n%s",
			stdout,
		)
	}
}

func TestRun_MarkMultiple(t *testing.T) {
	file := writeTempStarFile(t, "test_mark_multiple.star", `def test_complex():
    assert.eq(1, 1)

__test_meta__ = {
    "test_complex": {"markers": ["slow", "integration", "database"]},
}
`)

	tests := []struct {
		marker string
		want   bool
	}{
		{marker: "slow", want: true},
		{marker: "integration", want: true},
		{marker: "database", want: true},
		{marker: "fast", want: false},
		{marker: "not slow", want: false},
	}

	for _, tc := range tests {
		code, stdout, _ := runSkytest(t, "-m", tc.marker, "-v", file)
		hasTest := strings.Contains(stdout, "PASS") && strings.Contains(stdout, "test_complex")

		if tc.want && !hasTest {
			t.Errorf("-m %q: expected test_complex to run, output:\n%s", tc.marker, stdout)
		}
		if !tc.want && hasTest {
			t.Errorf("-m %q: expected test_complex to NOT run, output:\n%s", tc.marker, stdout)
		}
		if tc.want && code != exitOK {
			t.Errorf("-m %q: expected exit code 0, got %d", tc.marker, code)
		}
	}
}
