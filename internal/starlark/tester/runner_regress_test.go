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

func TestTestScopedFixtureSharedWithinTest(t *testing.T) {
	res := runSrc(t, "f.star", `
def fixture_db():
    return {}

def fixture_user(db):
    db["user"] = 1
    return db

def test_shared(db, user):
    assert.eq(db.get("user"), 1)
`, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("expected pass, got %+v", res.Tests)
	}
}

func TestFixtureCycleReportsError(t *testing.T) {
	res := runSrc(t, "f.star", `
def fixture_a(b):
    return 1

def fixture_b(a):
    return 2

def test_x(a):
    pass
`, DefaultOptions())
	if len(res.Tests) != 1 || res.Tests[0].Passed || res.Tests[0].Error == nil {
		t.Fatalf("expected failure, got %+v", res.Tests)
	}
	if !strings.Contains(res.Tests[0].Error.Error(), "cycle") {
		t.Errorf("error = %v, want cycle message", res.Tests[0].Error)
	}
}

func TestMockResetBetweenRegularTests(t *testing.T) {
	res := runSrc(t, "m.star", `
def test_a(mock):
    m = mock.wrap(len)
    m([1])
    assert.eq(mock.call_count(m), 1)

def test_b(mock):
    m = mock.wrap(len)
    m([1])
    assert.eq(mock.call_count(m), 1)
`, DefaultOptions())
	for _, tr := range res.Tests {
		if !tr.Passed {
			t.Errorf("%s failed: %v", tr.Name, tr.Error)
		}
	}
}

func TestSnapshotInParametrizedTest(t *testing.T) {
	file := filepath.Join(t.TempDir(), "p.star")
	res := runSrc(t, file, `
__test_params__ = {"test_p": [{"name": "c1"}]}

def test_p(case):
    assert.snapshot("hello", "p_snap")
`, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("expected pass, got %+v (err %v)", res.Tests, res.Tests[0].Error)
	}
}

func TestTeardownAfterFixtureFailureAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		param      bool
	}{
		{"fixture", "def test_case(missing): pass", false},
		{"parameter fixture", "def test_case(case, missing): pass", true},
		{"timeout", "def test_case():\n    for i in range(1000000000): pass", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			mark := starlark.NewBuiltin("mark", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
				called = true
				return starlark.None, nil
			})
			globals, err := starlark.ExecFile(&starlark.Thread{Name: "load"}, "test.star", "def setup(): pass\ndef teardown(): mark()\n"+tc.body, starlark.StringDict{"mark": mark})
			if err != nil {
				t.Fatal(err)
			}
			opts := DefaultOptions()
			opts.Timeout = 20 * time.Millisecond
			r := New(opts)
			test := globals["test_case"].(*starlark.Function)
			setup := globals["setup"].(*starlark.Function)
			teardown := globals["teardown"].(*starlark.Function)
			if tc.param {
				r.runParametrizedTest(nil, tc.name, "test.star", test, setup, teardown, nil, NewFixtureRegistry(), starlark.NewDict(0))
			} else {
				r.runSingleTest(nil, tc.name, "test.star", test, setup, teardown, nil, NewFixtureRegistry())
			}
			if !called {
				t.Fatal("teardown did not run")
			}
		})
	}
}

func TestMockCalledWithEmptyAndKeywords(t *testing.T) {
	res := runSrc(t, "mock.star", `
def test_mock(mock):
    m = mock.wrap(len)
    mock.when(m).then_return("default")
    mock.when(m).called_with().then_return("empty")
    mock.when(m).called_with(x=1, y=2).then_return("keywords")
    assert.eq(m(), "empty")
    assert.eq(m(y=2, x=1), "keywords")
    assert.eq(m(x=3), "default")
`, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v", res.Tests)
	}
}

func TestMockCalledWithComparesValues(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"dict order", `
    when(m).called_with({"a": 1, "b": 2}).then_return("stub")
    assert.eq(m({"b": 2, "a": 1}), "stub")`},
		{"int and float", `
    when(m).called_with(1).then_return("stub")
    assert.eq(m(1.0), "stub")
    assert.eq(m("1"), "real")`},
		{"functions by identity", `
    f = lambda x: 1
    when(m).called_with(f).then_return("stub")
    assert.eq(m(f), "stub")
    assert.eq(m(lambda x: 2), "real")`},
		{"unhashable arguments", `
    when(m).called_with([1, {"k": [2]}], k = {"a": []}).then_return("stub")
    assert.eq(m([1, {"k": [2]}], k = {"a": []}), "stub")
    assert.eq(m([1, {"k": [3]}], k = {"a": []}), "real")`},
		{"keyword order and names", `
    when(m).called_with(x = 1, y = 2).then_return("stub")
    assert.eq(m(y = 2, x = 1), "stub")
    assert.eq(m(x = 2, y = 1), "real")
    assert.eq(m(x = 1, z = 2), "real")
    assert.eq(m(x = 1), "real")
    assert.eq(m(1, y = 2), "real")`},
		{"last definition wins", `
    when(m).called_with({"a": 1, "b": 2}).then_return("first")
    when(m).called_with(3).then_return("other")
    when(m).called_with({"b": 2, "a": 1}).then_return("last")
    assert.eq(m({"a": 1, "b": 2}), "last")
    assert.eq(m(3), "other")`},
		{"specific before default", `
    when(m).called_with(1).then_return("one")
    when(m).then_return("default")
    assert.eq(m(1), "one")
    assert.eq(m(2), "default")`},
		{"argument count", `
    when(m).called_with(1).then_return("stub")
    assert.eq(m(1), "stub")
    assert.eq(m(1, 2), "real")
    assert.eq(m(), "real")`},
		{"bound method is a new value each time", `
    l = []
    f = l.append
    when(m).called_with(f).then_return("stub")
    assert.eq(m(f), "stub")
    assert.eq(m(l.append), "real")`},
		{"argument changed after called_with", `
    l = [1]
    when(m).called_with(l).then_return("stub")
    l.append(2)
    assert.eq(m([1]), "real")
    assert.eq(m([1, 2]), "stub")`},
		{"calls keep their keyword order", `
    when(m).called_with(x = 1, y = 2).then_return("stub")
    assert.eq(m(y = 2, x = 1), "stub")
    assert.eq(mock.calls(m)[0]["kwargs"].keys(), ["y", "x"])`},
		{"cyclic keyword value is an error", `
    c = []
    c.append(c)
    when(m).called_with(k = c).then_return("stub")
    assert.fails(lambda: m(k = c), "comparison exceeded maximum recursion depth")`},
		{"deep nesting is an error for the same object", `
    deep = []
    for _ in range(12):
        deep = [deep]
    when(m).called_with(deep).then_return("stub")
    assert.fails(lambda: m(deep), "comparison exceeded maximum recursion depth")`},
		{"cyclic argument is an error", `
    def cyclic():
        x = []
        x.append(x)
        return x
    when(m).called_with(cyclic()).then_return("stub")
    assert.eq(m([]), "real")
    c = cyclic()
    assert.fails(lambda: m(c), "comparing arguments with called_with: comparison exceeded maximum recursion depth")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "def real(*args, **kwargs): return \"real\"\n" +
				"def test_mock(mock):\n    when = mock.when\n    m = mock.wrap(real)" + tc.body + "\n"
			res := runSrc(t, "mock.star", src, DefaultOptions())
			if len(res.Tests) != 1 || !res.Tests[0].Passed {
				t.Fatalf("got %+v", res.Tests)
			}
		})
	}
}

func TestAssertFailsExplicitNone(t *testing.T) {
	res := runSrc(t, "fails.star", `
def broken(): fail("boom")
def test_fails(): assert.fails(broken, None)
`, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v", res.Tests)
	}
}

func TestTopLevelHonorsTimeout(t *testing.T) {
	opts := DefaultOptions()
	opts.Timeout = 20 * time.Millisecond
	start := time.Now()
	_, err := New(opts).RunFile("timeout.star", []byte("def spin():\n    for i in range(1000000000): pass\nspin()\n"))
	if err == nil || !strings.Contains(err.Error(), "timeout after") {
		t.Fatalf("expected timeout, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("timeout took too long")
	}
}

func TestConftestDirectoryIsIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "conftest.star"), 0755); err != nil {
		t.Fatal(err)
	}
	res := runSrc(t, filepath.Join(dir, "test.star"), "def test_a(): pass\n", DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v", res.Tests)
	}
}

func TestFixtureOptionalAndVariadicParameters(t *testing.T) {
	res := runSrc(t, "fixture.star", `
def fixture_value(optional=7, *args, extra=8, **kwargs): return optional + extra
def test_value(value, other=9, *args, keyword=10, **kwargs):
    assert.eq(value, 15)
    assert.eq(other, 9)
    assert.eq(keyword, 10)
`, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v", res.Tests)
	}
}

func TestConftestStopsAtProjectMarker(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	sub := filepath.Join(root, "pkg")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(parent, "conftest.star"), filepath.Join(root, "conftest.star"), filepath.Join(root, "MODULE.bazel")} {
		if err := os.WriteFile(name, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	got := New(DefaultOptions()).findConftestFiles(filepath.Join(sub, "test.star"))
	if len(got) != 1 || got[0] != filepath.Join(root, "conftest.star") {
		t.Fatalf("got %v", got)
	}
}

func TestConftestOutsideWorkingDirectoryRetainsAncestors(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "pkg")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(root, "conftest.star")
	if err := os.WriteFile(conf, nil, 0644); err != nil {
		t.Fatal(err)
	}
	got := New(DefaultOptions()).findConftestFiles(filepath.Join(sub, "test.star"))
	found := false
	for _, path := range got {
		if path == conf {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing %s from %v", conf, got)
	}
}

func TestPrintCaptured(t *testing.T) {
	res := runSrc(t, "print.star", `
print("module")
def setup(): print("setup")
def teardown(): print("teardown")
def test_print(): print("test")
`, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed || res.Tests[0].Output != "setup\ntest\nteardown\n" {
		t.Fatalf("got %+v", res.Tests)
	}
	if res.Output != "module\n" {
		t.Fatalf("module output %q", res.Output)
	}
}

func TestPreludeAndConftestHonorTimeout(t *testing.T) {
	for _, kind := range []string{"prelude", "conftest"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, kind+".star")
			if err := os.WriteFile(path, []byte("def spin():\n    for i in range(1000000000): pass\nspin()\n"), 0644); err != nil {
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
	output.print(nil, strings.Repeat("a", captureLimit-1)+"😀")
	output.print(nil, "ignored")
	got := output.String()
	if !utf8.ValidString(got) || len(got) > captureLimit+len(captureTruncated) || !strings.HasSuffix(got, captureTruncated) || strings.Contains(got, "ignored") {
		t.Fatalf("invalid truncated output: len=%d suffix=%q", len(got), got[max(0, len(got)-40):])
	}
	output.Reset()
	output.print(nil, "ok")
	if got := output.String(); got != "ok\n" {
		t.Fatalf("reset output = %q", got)
	}
}

func TestCapturedOutputBoundedAcrossFixturesAndTeardown(t *testing.T) {
	result := runSrc(t, "bounded.star", `
print("😀" * 300000)
def fixture_value():
    print("😀" * 200000)
    return 1
def teardown(): print("😀" * 200000)
def test_value(value): print("😀" * 200000)
`, DefaultOptions())
	if len(result.Tests) != 1 || !result.Tests[0].Passed {
		t.Fatalf("unexpected tests: %+v", result.Tests)
	}
	for _, output := range []string{result.Output, result.Tests[0].Output} {
		if !utf8.ValidString(output) || len(output) > captureLimit+len(captureTruncated) || !strings.HasSuffix(output, captureTruncated) {
			t.Errorf("invalid bounded output, len=%d", len(output))
		}
	}
}

func TestLoadResolvesRelativeAndCachesModules(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	for path, src := range map[string]string{
		filepath.Join(dir, "helper.star"):  "print('loaded')\ndef value(): return 7\n",
		filepath.Join(sub, "middle.star"):  "load('../helper.star', 'value')\ndef answer(): return value()\n",
		filepath.Join(dir, "prelude.star"): "load('helper.star', 'value')\npreloaded = value()\n",
	} {
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	opts := DefaultOptions()
	opts.Preludes = []string{filepath.Join(dir, "prelude.star")}
	res := runSrc(t, filepath.Join(dir, "main.star"), "load('sub/middle.star', 'answer')\ndef test_value(): assert.eq(answer() + preloaded, 14)\n", opts)
	if len(res.Tests) != 1 || !res.Tests[0].Passed || strings.Count(res.Output, "loaded") != 1 {
		t.Fatalf("result=%+v tests=%+v", res, res.Tests)
	}
}

func TestLoadCycleAndExternalLabelErrors(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.star")
	b := filepath.Join(dir, "b.star")
	if err := os.WriteFile(a, []byte("load('b.star', 'b')\na = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("load('a.star', 'a')\nb = 1\n"), 0644); err != nil {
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
	if err := os.WriteFile(module, []byte("def spin():\n    for i in range(1000000000): pass\nspin()\nvalue = 1\n"), 0644); err != nil {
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
	for _, tc := range []struct {
		name, src string
		wantErr   []string // empty: an expected failure
	}{
		{"body", "def test_a():\n" + failing, nil},
		{"body with cleanup", "def setup(): pass\ndef teardown(): pass\ndef test_a():\n" + failing, nil},
		{"setup", "def setup(): fail(\"setup broke\")\ndef test_a(): pass\n", []string{"setup broke"}},
		{"teardown after pass", "def teardown(): fail(\"teardown broke\")\ndef test_a(): pass\n", []string{"teardown broke"}},
		{"teardown after failure", "def teardown(): fail(\"teardown broke\")\ndef test_a():\n" + failing, []string{"body broke", "teardown broke"}},
		{"missing fixture", "def test_a(tmpdri): pass\n", []string{"tmpdri"}},
		{"failing fixture", "def fixture_db(): fail(\"fixture broke\")\ndef test_a(db): pass\n", []string{"fixture broke"}},
		{"case body", params + "def test_a(case):\n" + failing, nil},
		{"case setup", params + "def setup(): fail(\"setup broke\")\ndef test_a(case): pass\n", []string{"setup broke"}},
		{"case teardown", params + "def teardown(): fail(\"teardown broke\")\ndef test_a(case): pass\n", []string{"teardown broke"}},
		{"case missing fixture", params + "def test_a(case, tmpdri): pass\n", []string{"tmpdri"}},
		{"case not accepted", params + "def test_a(): pass\n", []string{"accepts no arguments"}},
		{"case not accepted by keyword-only", params + "def test_a(*, case = None, **kwargs): pass\n", []string{"positional"}},
		{"case in varargs", params + "def test_a(*args):\n" + failing, nil},
		{"case in varargs with fixture", params + "def fixture_db(): return 7\ndef test_a(*args, db):\n    if args == ({\"x\": 1},) and db == 7: fail(\"body broke\")\n", nil},
		{"case in varargs with missing fixture", params + "def test_a(*args, tmpdri): pass\n", []string{"\"tmpdri\" not found"}},
		{"case in varargs with failing fixture", params + "def fixture_db(): fail(\"fixture broke\")\ndef test_a(*args, db): pass\n", []string{"fixture broke"}},
	} {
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
			if got.Passed || got.XFail || got.XPass || got.Error == nil || !res.HasFailures() {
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
	res := runSrc(t, "varargs.star", `
def fixture_db(): return 7
__test_params__ = {"test_a": [{"x": 1}]}
def test_a(*args, db):
    assert.eq(args, ({"x": 1},))
    assert.eq(db, 7)
`, DefaultOptions())
	if len(res.Tests) != 1 || !res.Tests[0].Passed {
		t.Fatalf("got %+v, want a pass", res.Tests)
	}
}
