package tester

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAssertContainsTupleAndBytes(t *testing.T) {
	res := runSrc(t, "c.star", `
def test_tuple():
    assert.contains((1, 2), 1)

def test_bytes():
    assert.contains(b"abc", b"bc")
    assert.contains(b"abc", 97)
`, DefaultOptions())
	if len(res.Tests) != 2 {
		t.Fatalf("got %d tests", len(res.Tests))
	}
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("%s failed: %v", tr.Name, tr.Error)
		}
	}
}

func TestJUnitXPassAndSkipped(t *testing.T) {
	rr := &RunResult{Files: []FileResult{{
		File: "f.star",
		Tests: []TestResult{
			{Name: "test_xpass", XFail: true, XPass: true, Passed: false},
			{Name: "test_skip", Skipped: true, Passed: true, SkipReason: "later"},
			{Name: "test_fail", Error: errors.New("boom")},
			{Name: "test_ok", Passed: true},
		},
	}}}
	var buf bytes.Buffer
	(&JUnitReporter{}).ReportSummary(&buf, rr)
	out := buf.String()
	if n := strings.Count(out, "<failure"); n != 2 {
		t.Errorf("failures = %d, want 2\n%s", n, out)
	}
	if !strings.Contains(out, "<skipped") {
		t.Errorf("missing <skipped/>\n%s", out)
	}
	if !strings.Contains(out, `failures="2"`) {
		t.Errorf("suite failure count wrong\n%s", out)
	}
}

func TestFilterNotCaseInsensitive(t *testing.T) {
	for _, f := range []string{"Not slow", "NOT slow", "not slow"} {
		opts := DefaultOptions()
		opts.Filter = f
		r := New(opts)
		if r.matchesFilter("test_slow") {
			t.Errorf("%q should exclude test_slow", f)
		}
		if !r.matchesFilter("test_fast") {
			t.Errorf("%q should include test_fast", f)
		}
	}
}

func TestTestNamesMatchParametrizedBase(t *testing.T) {
	opts := DefaultOptions()
	opts.TestNames = []string{"test_p"}
	res := runSrc(t, "p.star", `
__test_params__ = {"test_p": [{"name": "a"}, {"name": "b"}]}

def test_p(case):
    pass

def test_other():
    pass
`, opts)
	if len(res.Tests) != 2 {
		t.Fatalf("got %d tests, want 2 parametrized cases: %+v", len(res.Tests), res.Tests)
	}
}

func TestAssertContainersAcceptRange(t *testing.T) {
	res := runSrc(t, "range_test.star", `
def test_range():
    assert.contains(range(3), 1)
    assert.contains(range(0, 10, 5), 5)
    assert.len(range(3), 3)
    assert.empty(range(0))
    assert.not_empty(range(3))
    assert.fails(lambda: assert.contains(range(3), 3), "expected range(3) to contain 3")
    assert.fails(lambda: assert.contains(range(3), "1"), "expected range(3) to contain")
    assert.fails(lambda: assert.len(range(3), 2), "expected len(range) == 2, got 3")
    assert.fails(lambda: assert.empty(range(3)), "expected range to be empty, got length 3")
    assert.fails(lambda: assert.not_empty(range(0)), "expected range to not be empty")

def test_unsupported():
    for v, name in [(1, "int"), (None, "NoneType"), (struct(a = 1), "struct"), (len, "builtin_function_or_method")]:
        assert.fails(lambda: assert.contains(v, 1), "assert.contains: unsupported container type " + name)
        assert.fails(lambda: assert.len(v, 1), "assert.len: type " + name + " has no len()")
        assert.fails(lambda: assert.empty(v), "assert.empty: type " + name + " has no len()")
        assert.fails(lambda: assert.not_empty(v), "assert.not_empty: type " + name + " has no len()")
`, DefaultOptions())
	if len(res.Tests) != 2 {
		t.Fatalf("got %d tests, want 2", len(res.Tests))
	}
	for _, r := range res.Tests {
		if !r.Passed {
			t.Errorf("%s: %v", r.Name, r.Error)
		}
	}
}

func TestInvalidTestParamsAreErrors(t *testing.T) {
	for _, tc := range []struct{ name, params, want string }{
		{"non-dict case", `{"test_p": [{"x": 1}, ("bad", 2)]}`, "case 1"},
		{"unknown test", `{"test_typo": [{"x": 1}]}`, "test_typo"},
		{"tuple cases", `{"test_p": ({"x": 1},)}`, "list"},
		{"duplicate names", `{"test_p": [{"name": "one"}, {"name": "one"}]}`, "one"},
		{"empty cases", `{"test_p": []}`, "empty"},
		{"bad name", `{"test_p": [{"name": 1}]}`, "name"},
		{"invalid container", `[]`, "dict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "__test_params__ = " + tc.params + "\ndef test_p(c = None):\n    pass\n"
			_, err := New(DefaultOptions()).RunFile("params.star", []byte(src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want mentioning %q", err, tc.want)
			}
		})
	}
}

func TestInvalidTestMetaIsAnError(t *testing.T) {
	for _, tc := range []struct{ name, meta, want string }{
		{"invalid container", `[1]`, "__test_meta__ must be a dict, got list"},
		{"non-string test name", `{1: {"skip": True}}`, "test name string, got int"},
		{"unknown test", `{"test_gone": {"skip": True}}`, `unknown test "test_gone"`},
		{"non-dict options", `{"test_a": "skip"}`, `__test_meta__["test_a"] must be a dict, got string`},
		{"skip number", `{"test_a": {"skip": 1}}`, "skip must be a bool or a reason string, got int"},
		{"skip None", `{"test_a": {"skip": None}}`, "skip must be a bool or a reason string, got NoneType"},
		{"xfail list", `{"test_a": {"xfail": ["bug"]}}`, "xfail must be a bool or a reason string, got list"},
		{"markers tuple", `{"test_a": {"markers": ("slow",)}}`, "markers must be a list, got tuple"},
		{"markers string", `{"test_a": {"markers": "slow"}}`, "markers must be a list, got string"},
		{"non-string marker", `{"test_a": {"markers": ["slow", 1]}}`, "marker 1 must be a string, got int"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "__test_meta__ = " + tc.meta + "\ndef test_a():\n    pass\n"
			_, err := New(DefaultOptions()).RunFile("meta.star", []byte(src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want mentioning %q", err, tc.want)
			}
		})
	}
}

func TestValidTestMetaLoads(t *testing.T) {
	for _, meta := range []string{
		`{}`,
		`{"test_a": {}}`,
		`{"test_a": {"skip": False, "xfail": False, "markers": []}}`,
		// RFC-001 proposes skip_if and timeout: an unsupported option is ignored,
		// like an extra key in a __test_params__ case.
		`{"test_a": {"skip_if": "os != 'linux'", "timeout": 60}}`,
		// Naming a test that a filter leaves out is not a mistake.
		`{"test_b": {"skip": True}}`,
	} {
		opts := DefaultOptions()
		opts.TestNames = []string{"test_a"}
		res := runSrc(t, "meta.star", "__test_meta__ = "+meta+"\ndef test_a():\n    pass\ndef test_b():\n    pass\n", opts)
		if len(res.Tests) != 1 || !res.Tests[0].Passed || res.Tests[0].Skipped || res.Tests[0].XFail {
			t.Errorf("%s: got %+v, want test_a to pass", meta, res.Tests)
		}
	}
}

func TestJUnitDurationsUseDecimal(t *testing.T) {
	result := &RunResult{Duration: 20750 * time.Nanosecond, Files: []FileResult{{File: "f.star", Duration: 20750 * time.Nanosecond, Tests: []TestResult{{Name: "test_a", Passed: true, Duration: 20750 * time.Nanosecond}}}}}
	var out bytes.Buffer
	(&JUnitReporter{}).ReportSummary(&out, result)
	if strings.Count(out.String(), `time="0.00002075"`) != 3 {
		t.Fatalf("output=%s", out.String())
	}
}
