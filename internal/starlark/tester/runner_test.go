package tester

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"go.starlark.net/starlark"
)

func runSrc(t *testing.T, filename, src string, opts Options) *FileResult {
	t.Helper()
	res, err := New(opts).RunFile(filename, []byte(src))
	if err != nil {
		t.Fatalf("RunFile: %v", err)
	}
	return res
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
	src := `__test_params__ = {"test_p": [{"name": "a"}, {"name": "b"}]}

def test_p(case):
    pass

def test_other():
    pass
`
	res := runSrc(t, "p.star", src, opts)
	if len(res.Tests) != 2 {
		t.Fatalf("got %d tests, want 2 parametrized cases: %+v", len(res.Tests), res.Tests)
	}
}

func TestInvalidTestParamsAreErrors(t *testing.T) {
	cases := []struct {
		name   string
		params string
		want   string
	}{
		{"non-dict case", `{"test_p": [{"x": 1}, ("bad", 2)]}`, "case 1"},
		{"unknown test", `{"test_typo": [{"x": 1}]}`, "test_typo"},
		{"tuple cases", `{"test_p": ({"x": 1},)}`, "list"},
		{"duplicate names", `{"test_p": [{"name": "one"}, {"name": "one"}]}`, "one"},
		{"empty cases", `{"test_p": []}`, "empty"},
		{"bad name", `{"test_p": [{"name": 1}]}`, "name"},
		{"invalid container", `[]`, "dict"},
	}
	for _, tc := range cases {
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
	cases := []struct {
		name string
		meta string
		want string
	}{
		{
			name: "invalid container",
			meta: `[1]`,
			want: "__test_meta__ must be a dict, got list",
		},
		{
			name: "non-string test name",
			meta: `{1: {"skip": True}}`,
			want: "test name string, got int",
		},
		{
			name: "unknown test",
			meta: `{"test_gone": {"skip": True}}`,
			want: `unknown test "test_gone"`,
		},
		{
			name: "non-dict options",
			meta: `{"test_a": "skip"}`,
			want: `__test_meta__["test_a"] must be a dict, got string`,
		},
		{
			name: "skip number",
			meta: `{"test_a": {"skip": 1}}`,
			want: "skip must be a bool or a reason string, got int",
		},
		{
			name: "skip None",
			meta: `{"test_a": {"skip": None}}`,
			want: "skip must be a bool or a reason string, got NoneType",
		},
		{
			name: "xfail list",
			meta: `{"test_a": {"xfail": ["bug"]}}`,
			want: "xfail must be a bool or a reason string, got list",
		},
		{
			name: "markers tuple",
			meta: `{"test_a": {"markers": ("slow",)}}`,
			want: "markers must be a list, got tuple",
		},
		{
			name: "markers string",
			meta: `{"test_a": {"markers": "slow"}}`,
			want: "markers must be a list, got string",
		},
		{
			name: "non-string marker",
			meta: `{"test_a": {"markers": ["slow", 1]}}`,
			want: "marker 1 must be a string, got int",
		},
	}
	for _, tc := range cases {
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
	metas := []string{
		`{}`,
		`{"test_a": {}}`,
		`{"test_a": {"skip": False, "xfail": False, "markers": []}}`,
		// RFC-001 proposes skip_if and timeout: an unsupported option is ignored,
		// like an extra key in a __test_params__ case.
		`{"test_a": {"skip_if": "os != 'linux'", "timeout": 60}}`,
		// Naming a test that a filter leaves out is not a mistake.
		`{"test_b": {"skip": True}}`,
	}
	const body = `
def test_a():
    pass

def test_b():
    pass
`
	for _, meta := range metas {
		opts := DefaultOptions()
		opts.TestNames = []string{"test_a"}
		res := runSrc(t, "meta.star", "__test_meta__ = "+meta+body, opts)
		plainPass := len(res.Tests) == 1 &&
			res.Tests[0].Passed &&
			!res.Tests[0].Skipped &&
			!res.Tests[0].XFail
		if !plainPass {
			t.Errorf("%s: got %+v, want test_a to pass", meta, res.Tests)
		}
	}
}

func TestMetadataNamesAnyFunctionInTheFile(t *testing.T) {
	opts := DefaultOptions()
	opts.TestPrefix = "check_"
	const defs = `
other = 1

def test_a(c = None):
    pass

def check_b():
    pass
`
	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name: "meta outside the prefix",
			src:  `__test_meta__ = {"test_a": {"skip": True}}`,
		},
		{
			name: "params outside the prefix",
			src:  `__test_params__ = {"test_a": [{"x": 1}]}`,
		},
		{
			name:    "meta unknown",
			src:     `__test_meta__ = {"test_gone": {"skip": True}}`,
			wantErr: `__test_meta__: unknown test "test_gone"`,
		},
		{
			name:    "params unknown",
			src:     `__test_params__ = {"test_gone": [{"x": 1}]}`,
			wantErr: `__test_params__: unknown test "test_gone"`,
		},
		{
			name:    "meta not a function",
			src:     `__test_meta__ = {"other": {"skip": True}}`,
			wantErr: `__test_meta__: unknown test "other"`,
		},
		{
			name:    "params not a function",
			src:     `__test_params__ = {"other": [{"x": 1}]}`,
			wantErr: `__test_params__: unknown test "other"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := New(opts).RunFile("prefix.star", []byte(tc.src+defs))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error=%v, want mentioning %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Tests) != 1 || res.Tests[0].Name != "check_b" || !res.Tests[0].Passed {
				t.Fatalf("got %+v, want only check_b to pass", res.Tests)
			}
		})
	}
}

func TestTeardownAfterFixtureFailureAndTimeout(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		param bool
	}{
		{
			name: "fixture",
			body: "def test_case(missing): pass",
		},
		{
			name:  "parameter fixture",
			body:  "def test_case(case, missing): pass",
			param: true,
		},
		{
			name: "timeout",
			body: `def test_case():
    for i in range(1000000000):
        pass`,
		},
	}
	const hooks = `def setup():
    pass

def teardown():
    mark()

`
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			mark := starlark.NewBuiltin("mark", func(
				_ *starlark.Thread,
				_ *starlark.Builtin,
				_ starlark.Tuple,
				_ []starlark.Tuple,
			) (starlark.Value, error) {
				called = true
				return starlark.None, nil
			})

			thread := &starlark.Thread{Name: "load"}
			predeclared := starlark.StringDict{"mark": mark}
			globals, err := starlark.ExecFile(thread, "test.star", hooks+tc.body, predeclared)
			if err != nil {
				t.Fatal(err)
			}

			opts := DefaultOptions()
			opts.Timeout = 20 * time.Millisecond
			r := New(opts)

			testFn := globals["test_case"].(*starlark.Function)
			setupFn := globals["setup"].(*starlark.Function)
			teardownFn := globals["teardown"].(*starlark.Function)

			var caseDict *starlark.Dict
			if tc.param {
				caseDict = starlark.NewDict(0)
			}
			r.runTest(tc.name, "test.star", testFn, setupFn, teardownFn, NewFixtureRegistry(), caseDict)
			if !called {
				t.Fatal("teardown did not run")
			}
		})
	}
}

func TestTopLevelHonorsTimeout(t *testing.T) {
	opts := DefaultOptions()
	opts.Timeout = 20 * time.Millisecond

	src := []byte(`def spin():
    for i in range(1000000000):
        pass

spin()
`)
	start := time.Now()
	_, err := New(opts).RunFile("timeout.star", src)
	if err == nil || !strings.Contains(err.Error(), "timeout after") {
		t.Fatalf("expected timeout, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("timeout took too long")
	}
}

func TestPrintCaptured(t *testing.T) {
	src := `print("module")

def setup():
    print("setup")

def teardown():
    print("teardown")

def test_print():
    print("test")
`
	res := runSrc(t, "print.star", src, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed || res.Tests[0].Output != "setup\ntest\nteardown\n" {
		t.Fatalf("got %+v", res.Tests)
	}
	if res.Output != "module\n" {
		t.Fatalf("module output %q", res.Output)
	}
}

func TestPreludeAndConftestHonorTimeout(t *testing.T) {
	spinSrc := []byte(`def spin():
    for i in range(1000000000):
        pass

spin()
`)
	for _, kind := range []string{"prelude", "conftest"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, kind+".star")
			if err := os.WriteFile(path, spinSrc, 0o644); err != nil {
				t.Fatal(err)
			}

			opts := DefaultOptions()
			opts.Timeout = 20 * time.Millisecond
			if kind == "prelude" {
				opts.Preludes = []string{path}
			}

			_, err := New(opts).RunFile(filepath.Join(dir, "test.star"), []byte("def test_ok(): pass\n"))
			if err == nil || !strings.Contains(err.Error(), "timeout after") {
				t.Fatalf("expected timeout, got %v", err)
			}
		})
	}
}

func TestCaptureBufferBoundedUTF8(t *testing.T) {
	var output captureBuffer
	output.print(nil, strings.Repeat("a", captureLimit-1)+"\U0001f600")
	output.print(nil, "ignored")

	got := output.String()
	validTruncated := utf8.ValidString(got) &&
		len(got) <= captureLimit+len(captureTruncated) &&
		strings.HasSuffix(got, captureTruncated) &&
		!strings.Contains(got, "ignored")
	if !validTruncated {
		t.Fatalf("invalid truncated output: len=%d suffix=%q", len(got), got[max(0, len(got)-40):])
	}

	output.Reset()
	output.print(nil, "ok")
	if got := output.String(); got != "ok\n" {
		t.Fatalf("reset output = %q", got)
	}
}

func TestCapturedOutputBoundedAcrossFixturesAndTeardown(t *testing.T) {
	src := `print("\U0001f600" * 300000)

def fixture_value():
    print("\U0001f600" * 200000)
    return 1

def teardown():
    print("\U0001f600" * 200000)

def test_value(value):
    print("\U0001f600" * 200000)
`
	result := runSrc(t, "bounded.star", src, DefaultOptions())
	if len(result.Tests) != 1 || !result.Tests[0].Passed {
		t.Fatalf("unexpected tests: %+v", result.Tests)
	}

	for _, output := range []string{result.Output, result.Tests[0].Output} {
		validBounded := utf8.ValidString(output) &&
			len(output) <= captureLimit+len(captureTruncated) &&
			strings.HasSuffix(output, captureTruncated)
		if !validBounded {
			t.Errorf("invalid bounded output, len=%d", len(output))
		}
	}
}

func TestLoadResolvesRelativeAndCachesModules(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		filepath.Join(dir, "helper.star"): `print("loaded")

def value():
    return 7
`,
		filepath.Join(sub, "middle.star"): `load("../helper.star", "value")

def answer():
    return value()
`,
		filepath.Join(dir, "prelude.star"): `load("helper.star", "value")

preloaded = value()
`,
	}
	for path, src := range files {
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	opts := DefaultOptions()
	opts.Preludes = []string{filepath.Join(dir, "prelude.star")}
	mainSrc := `load("sub/middle.star", "answer")

def test_value():
    assert.eq(answer() + preloaded, 14)
`
	res := runSrc(t, filepath.Join(dir, "main.star"), mainSrc, opts)
	if len(res.Tests) != 1 || !res.Tests[0].Passed || strings.Count(res.Output, "loaded") != 1 {
		t.Fatalf("result=%+v tests=%+v", res, res.Tests)
	}
}

func TestLoadCycleAndExternalLabelErrors(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.star")
	b := filepath.Join(dir, "b.star")
	if err := os.WriteFile(a, []byte("load('b.star', 'b')\na = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("load('a.star', 'a')\nb = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, src := range []string{"load('a.star', 'a')\n", "load('@repo//pkg:lib.bzl', 'x')\n"} {
		_, err := New(DefaultOptions()).RunFile(filepath.Join(dir, "test.star"), []byte(src))
		if err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}

func TestLoadModuleInitializationHonorsTimeout(t *testing.T) {
	dir := t.TempDir()
	module := filepath.Join(dir, "slow.star")
	slowSrc := []byte(`def spin():
    for i in range(1000000000):
        pass

spin()
value = 1
`)
	if err := os.WriteFile(module, slowSrc, 0o644); err != nil {
		t.Fatal(err)
	}

	opts := DefaultOptions()
	opts.Timeout = 20 * time.Millisecond
	_, err := New(opts).RunFile(filepath.Join(dir, "test.star"), []byte("load('slow.star', 'value')\n"))
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected timeout, got %v", err)
	}
}

func TestXFailCoversOnlyTheTestBody(t *testing.T) {
	const xfail = `__test_meta__ = {"test_a": {"xfail": "bug"}}` + "\n"
	const params = `__test_params__ = {"test_a": [{"x": 1}]}` + "\n"
	const failing = "    fail(\"body broke\")\n"

	cases := []struct {
		name    string
		src     string
		wantErr []string // empty: an expected failure
	}{
		{
			name: "body",
			src:  "def test_a():\n" + failing,
		},
		{
			name: "body with cleanup",
			src:  "def setup(): pass\ndef teardown(): pass\ndef test_a():\n" + failing,
		},
		{
			name:    "setup",
			src:     "def setup(): fail(\"setup broke\")\ndef test_a(): pass\n",
			wantErr: []string{"setup broke"},
		},
		{
			name:    "teardown after pass",
			src:     "def teardown(): fail(\"teardown broke\")\ndef test_a(): pass\n",
			wantErr: []string{"teardown broke"},
		},
		{
			name:    "teardown after failure",
			src:     "def teardown(): fail(\"teardown broke\")\ndef test_a():\n" + failing,
			wantErr: []string{"body broke", "teardown broke"},
		},
		{
			name:    "missing fixture",
			src:     "def test_a(tmpdri): pass\n",
			wantErr: []string{"tmpdri"},
		},
		{
			name:    "failing fixture",
			src:     "def fixture_db(): fail(\"fixture broke\")\ndef test_a(db): pass\n",
			wantErr: []string{"fixture broke"},
		},
		{
			name: "case body",
			src:  params + "def test_a(case):\n" + failing,
		},
		{
			name:    "case setup",
			src:     params + "def setup(): fail(\"setup broke\")\ndef test_a(case): pass\n",
			wantErr: []string{"setup broke"},
		},
		{
			name:    "case teardown",
			src:     params + "def teardown(): fail(\"teardown broke\")\ndef test_a(case): pass\n",
			wantErr: []string{"teardown broke"},
		},
		{
			name:    "case missing fixture",
			src:     params + "def test_a(case, tmpdri): pass\n",
			wantErr: []string{"tmpdri"},
		},
		{
			name:    "case not accepted",
			src:     params + "def test_a(): pass\n",
			wantErr: []string{"accepts no arguments"},
		},
		{
			name:    "case not accepted by keyword-only",
			src:     params + "def test_a(*, case = None, **kwargs): pass\n",
			wantErr: []string{"positional"},
		},
		{
			name: "case in varargs",
			src:  params + "def test_a(*args):\n" + failing,
		},
		{
			name: "case in varargs with fixture",
			src: params + `def fixture_db():
    return 7

def test_a(*args, db):
    if args == ({"x": 1},) and db == 7:
        fail("body broke")
`,
		},
		{
			name:    "case in varargs with missing fixture",
			src:     params + "def test_a(*args, tmpdri): pass\n",
			wantErr: []string{`"tmpdri" not found`},
		},
		{
			name:    "case in varargs with failing fixture",
			src:     params + "def fixture_db(): fail(\"fixture broke\")\ndef test_a(*args, db): pass\n",
			wantErr: []string{"fixture broke"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runSrc(t, "xfail.star", xfail+tc.src, DefaultOptions())
			if len(res.Tests) != 1 {
				t.Fatalf("got %d tests, want 1", len(res.Tests))
			}

			got := res.Tests[0]
			if len(tc.wantErr) == 0 {
				if !got.Passed || !got.XFail || res.HasFailures() {
					t.Fatalf("got %+v, want an expected failure", got)
				}
				if got.XFailReason != "bug" || got.Error != nil {
					t.Fatalf("reason = %q, error = %v, want \"bug\" and no error", got.XFailReason, got.Error)
				}
				return
			}

			plainFailure := !got.Passed &&
				!got.XFail &&
				!got.XPass &&
				got.Error != nil &&
				res.HasFailures()
			if !plainFailure {
				t.Fatalf("got %+v, want a plain failure", got)
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(got.Error.Error(), want) {
					t.Errorf("error = %v, want mentioning %q", got.Error, want)
				}
			}
		})
	}
}

func TestParametrizedVarargsWithFixture(t *testing.T) {
	src := `def fixture_db():
    return 7

__test_params__ = {"test_a": [{"x": 1}]}

def test_a(*args, db):
    assert.eq(args, ({"x": 1},))
    assert.eq(db, 7)
`
	res := runSrc(t, "varargs.star", src, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v, want a pass", res.Tests)
	}
}
