package skytest

import (
	"strings"
	"testing"
)

func TestRun_ParamBasic(t *testing.T) {
	file := writeTempStarFile(t, "test_param.star", `CASES = [
    {"name": "empty", "input": "", "want": 0},
    {"name": "single", "input": "a", "want": 1},
    {"name": "multi", "input": "abc", "want": 3},
]

def test_length(case):
    assert.eq(len(case["input"]), case["want"])

__test_params__ = {"test_length": CASES}
`)

	stdout, _ := mustPassSkytest(t, "-v", file)

	requireOutputContains(
		t,
		"stdout",
		stdout,
		"test_length[empty]",
		"test_length[single]",
		"test_length[multi]",
	)
}

func TestRun_ParamWithoutName(t *testing.T) {
	file := writeTempStarFile(t, "test_param_noname.star", `CASES = [
    {"input": "a", "want": 1},
    {"input": "ab", "want": 2},
    {"input": "abc", "want": 3},
]

def test_length(case):
    assert.eq(len(case["input"]), case["want"])

__test_params__ = {"test_length": CASES}
`)

	stdout, _ := mustPassSkytest(t, "-v", file)

	requireOutputContains(
		t,
		"stdout",
		stdout,
		"test_length[0]",
		"test_length[1]",
		"test_length[2]",
	)
}

func TestRun_ParamSomeFail(t *testing.T) {
	file := writeTempStarFile(t, "test_param_fail.star", `CASES = [
    {"name": "pass1", "input": "a", "want": 1},
    {"name": "fail", "input": "ab", "want": 999},
    {"name": "pass2", "input": "abc", "want": 3},
]

def test_length(case):
    assert.eq(len(case["input"]), case["want"])

__test_params__ = {"test_length": CASES}
`)

	_, stdout, _ := mustFailSkytest(t, "-v", file)

	requireOutputContains(
		t,
		"stdout",
		stdout,
		"test_length[pass1]",
		"test_length[fail]",
		"test_length[pass2]",
		"FAIL",
	)
}

func TestRun_ParamFilterByCase(t *testing.T) {
	file := writeTempStarFile(t, "test_param_filter.star", `CASES = [
    {"name": "empty", "input": "", "want": 0},
    {"name": "single", "input": "a", "want": 1},
    {"name": "multi", "input": "abc", "want": 3},
]

def test_length(case):
    assert.eq(len(case["input"]), case["want"])

__test_params__ = {"test_length": CASES}
`)

	stdout, _ := mustPassSkytest(t, "-k", "empty", "-v", file)

	requireOutputContains(t, "stdout", stdout, "test_length[empty]")
	if strings.Contains(stdout, "test_length[single]") && !strings.Contains(stdout, "skipped") {
		t.Errorf("expected test_length[single] to NOT be run, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "test_length[multi]") && !strings.Contains(stdout, "skipped") {
		t.Errorf("expected test_length[multi] to NOT be run, got:\n%s", stdout)
	}
}

func TestRun_ParamMultipleTests(t *testing.T) {
	file := writeTempStarFile(t, "test_param_multi.star", `LENGTH_CASES = [
    {"name": "empty", "input": "", "want": 0},
    {"name": "one", "input": "x", "want": 1},
]

UPPER_CASES = [
    {"name": "lower", "input": "abc", "want": "ABC"},
    {"name": "mixed", "input": "aBc", "want": "ABC"},
]

def test_length(case):
    assert.eq(len(case["input"]), case["want"])

def test_upper(case):
    assert.eq(case["input"].upper(), case["want"])

__test_params__ = {
    "test_length": LENGTH_CASES,
    "test_upper": UPPER_CASES,
}
`)

	stdout, _ := mustPassSkytest(t, "-v", file)

	requireOutputContains(
		t,
		"stdout",
		stdout,
		"test_length[empty]",
		"test_length[one]",
		"test_upper[lower]",
		"test_upper[mixed]",
	)
}
