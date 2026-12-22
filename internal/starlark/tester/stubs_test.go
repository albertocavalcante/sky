package tester

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/starlark"
)

const testStubs = `
def declare(*args, **kwargs):
    return stub.value("declare(...)", type = "Declared")

def twice(x):
    return 2 * x

host = stub.module("host", known = declare, limit = 3)
opaque = stub.value("opaque", type = "Label")
other = stub.value("other", "list")
Any = stub.record("Provider")
Pair = stub.record("Provider", fields = ["b", "a"])
Empty = stub.record("Provider", fields = [])
Other = stub.record("Provider", fields = {"a": "doc", "b": "doc"})
def _init(x):
    return {"x": x}
Made, new_made = stub.record("Provider", fields = ["x"], init = _init)
Broken, _ = stub.record("Provider", init = lambda: 1)
_private = 1
`

// stubTree writes files and a stub file, and returns options that use it.
func stubTree(t *testing.T, stubs string, files map[string]string) (string, Options) {
	t.Helper()
	dir := loadTree(t, files)
	path := filepath.Join(dir, "host.stubs")
	writeFile(t, path, stubs)
	opts := labelOptions(nil)
	opts.Stubs = []string{path}
	return dir, opts
}

// runStubbed runs one test with body after the statements in top.
func runStubbed(t *testing.T, top, body string) (TestResult, error) {
	t.Helper()
	dir, opts := stubTree(t, testStubs, nil)
	res, err := New(opts).RunFile(filepath.Join(dir, "t.star"), []byte(top+"\ndef test_x():\n    "+strings.ReplaceAll(body, "\n", "\n    ")+"\n"))
	if err != nil {
		return TestResult{}, err
	}
	return res.Tests[0], nil
}

func TestStubsAreVisibleInEveryFile(t *testing.T) {
	dir, opts := stubTree(t, testStubs, map[string]string{
		"MODULE.bazel":      "",
		"lib/a.bzl":         "load(':b.bzl', 'Info')\nmy_rule = declare(doc = 'x')\ndef make(n): return Info(n = twice(n))\n",
		"lib/b.bzl":         "Info = Any\n",
		"lib/conftest.star": "c = twice(1)\n",
		"prelude.star":      "p = twice(4)\n",
	})
	opts.Preludes = []string{filepath.Join(dir, "prelude.star")}
	src := "load('//lib:a.bzl', 'make', 'my_rule')\ndef test_x():\n    assert.eq(make(2).n, 4)\n    assert.eq(p, 8)\n    assert.eq(twice(3), 6)\n    assert.eq(type(my_rule), 'Declared')\n"
	res := runSrc(t, filepath.Join(dir, "lib", "t.star"), src, opts)
	if !res.Tests[0].Passed {
		t.Error(res.Tests[0].Error)
	}

	// Without the option nothing changes: a prelude does not reach loaded files.
	opts.Stubs = nil
	writeFile(t, filepath.Join(dir, "prelude.star"), "p = 8\ndef declare(**kw): pass\nAny = 1\ndef twice(x): return x\n")
	writeFile(t, filepath.Join(dir, "lib", "a.bzl"), "load(':b.bzl', 'Info')\n")
	_, err := New(opts).RunFile(filepath.Join(dir, "lib", "t.star"), []byte(src))
	wantLoadError(t, err, "cannot load //lib:a.bzl: cannot load :b.bzl", "undefined: Any")
}

// Every way to get information out of a placeholder fails the test with its
// name, also where Starlark itself cannot report an error.
func TestUsingAPlaceholderFails(t *testing.T) {
	for _, tc := range []struct{ expr, name string }{
		{"opaque()", "opaque"},
		{"declare()(name = 'x')", "declare(...)"},
		{"opaque.attr", "opaque.attr"},
		{"host.unknown", "host.unknown"},
		{"host.unknown(1)", "host.unknown"},
		{"host()", "host"},
		{"hasattr(host, 'unknown')", "host.unknown"},
		{"getattr(host, 'unknown', None)", "host.unknown"},
		{"1 if opaque else 2", "opaque"},
		{"not opaque", "opaque"},
		{"opaque or 1", "opaque"},
		{"bool(opaque)", "opaque"},
		{"any([opaque])", "opaque"},
		{"str(opaque)", "opaque"},
		{"'%s' % opaque", "opaque"},
		{"'{}'.format([opaque])", "opaque"},
		{"print(opaque)", "opaque"},
		{"json.encode(opaque)", "opaque"},
		{"opaque + [1]", "opaque"},
		{"[1] + opaque", "opaque"},
		{"opaque | {}", "opaque"},
		{"-opaque", "opaque"},
		{"1 in opaque", "opaque"},
		{"opaque[0]", "opaque"},
		{"[x for x in opaque]", "opaque"},
		{"list(opaque)", "opaque"},
		{"len(opaque)", "opaque"},
		{"{opaque: 1}", "opaque"},
		{"opaque == declare()", "opaque"},
		{"opaque < opaque", "opaque"},
		{"sorted([opaque, opaque])", "opaque"},
		{"assert.true(opaque)", "opaque"},
		{"str(Pair)", "Provider"},
		{"print(Made)", "Provider"},
		// Starlark compares values of different types without asking them.
		{"opaque != '7.0'", "opaque"},
		{"'7.0' == opaque", "opaque"},
		{"opaque == None", "opaque"},
		{"opaque in [7]", "opaque"},
		{"opaque in (None, 'x')", "opaque"},
		{"[opaque] == ['7.0']", "opaque"},
		{"{'a': opaque} == {'a': 1}", "opaque"},
		{"struct(a = opaque) == struct(a = 1)", "opaque"},
		{"[7].index(opaque)", "opaque"},
		{"[opaque].remove('7.0')", "opaque"},
		{"max([opaque, 1])", "opaque"},
		{"sorted(['a', opaque])", "opaque"},
		{"assert.ne(opaque, '7.0')", "opaque"},
		{"assert.ne('7.0', opaque)", "opaque"},
		{"assert.contains([1], opaque)", "opaque"},
		{"assert.contains(['7.0'], opaque)", "opaque"},
		{"assert.contains('text', opaque, 'message')", "opaque"},
		// The errors of built-in functions blame the caller, not the stub.
		{"','.join([opaque])", "opaque"},
		{"opaque.join(['a'])", "opaque.join"},
		{"int(opaque)", "opaque"},
		{"int(opaque, 10)", "opaque"},
		{"int(x = opaque)", "opaque"},
		{"int(x = opaque, base = 10)", "opaque"},
		{"int(base = 10, x = opaque)", "opaque"},
		{"int('1', base = opaque)", "opaque"},
		{"float(opaque)", "opaque"},
		{"range(opaque)", "opaque"},
		{"abs(opaque)", "opaque"},
		{"chr(opaque)", "opaque"},
		{"ord(opaque)", "opaque"},
		{"hash(opaque)", "opaque"},
		{"'%d' % opaque", "opaque"},
		{"'%d' % (opaque,)", "opaque"},
		{"'{}'.format(opaque)", "opaque"},
		{"repr({'a': [opaque]})", "opaque"},
		{"[1][opaque]", "opaque"},
		{"[1][opaque:]", "opaque"},
		{"'ab'[:opaque]", "opaque"},
		{"{'a': 1}[opaque]", "opaque"},
		{"{}.get(opaque)", "opaque"},
		{"opaque in {}", "opaque"},
		{"opaque in 'text'", "opaque"},
		{"opaque in range(3)", "opaque"},
		{"[1] * opaque", "opaque"},
		{"'a' * opaque", "opaque"},
		{"{} | opaque", "opaque"},
		{"[] + opaque", "opaque"},
		{"(lambda **kw: kw)(**opaque)", "opaque"},
		{"(lambda *args: args)(*opaque)", "opaque"},
		{"(lambda **kw: kw)(**{opaque: 1})", "opaque"},
		{"dict(opaque)", "opaque"},
		{"dict([opaque])", "opaque"},
		{"dict([(opaque, 1)])", "opaque"},
		{"{opaque: 1 for _ in [1]}", "opaque"},
		{"[1 for _ in [1] if opaque]", "opaque"},
		{"tuple(opaque)", "opaque"},
		{"zip([1], opaque)", "opaque"},
		{"enumerate(opaque)", "opaque"},
		{"enumerate([1], opaque)", "opaque"},
		{"reversed(opaque)", "opaque"},
		{"max(opaque)", "opaque"},
		{"sorted([1], key = opaque)", "opaque"},
		{"[].extend(opaque)", "opaque"},
		{"{}.update(opaque)", "opaque"},
		{"'a'.replace('a', opaque)", "opaque"},
		{"'a'.startswith(opaque)", "opaque"},
		{"'a'.split(opaque)", "opaque"},
		{"getattr(struct(), opaque, None)", "opaque"},
		{"json.decode(opaque)", "opaque"},
		{"json.encode({'a': opaque})", "opaque"},
		{"dir(opaque)", "opaque"},
		{"dir(host)", "host"},
		{"struct(**opaque)", "opaque"},
		{"Pair(**opaque)", "opaque"},
	} {
		want := "host stub " + tc.name + " has no implementation"
		// Neither ignoring the result, nor catching the error, nor expecting a
		// failure may turn misuse into success.
		for _, wrap := range []string{"y = %s", "assert.fails(lambda: %s)"} {
			res, err := runStubbed(t, "", fmt.Sprintf(wrap, tc.expr))
			if err != nil {
				t.Errorf("%s: %v", tc.expr, err)
			} else if res.Passed || !strings.Contains(fmt.Sprint(res.Error), want) {
				t.Errorf(wrap+": passed = %v, error = %v; want %q", tc.expr, res.Passed, res.Error, want)
			}
		}
		res, err := runStubbed(t, `__test_meta__ = {"test_x": {"xfail": True}}`, "y = "+tc.expr+"\nfail('expected')")
		if err != nil || res.Passed || res.XFail {
			t.Errorf("xfail with %s: %+v, %v", tc.expr, res, err)
		}
		// At the top level the file does not load.
		_, err = runStubbed(t, "y = "+tc.expr, "pass")
		wantLoadError(t, err, want)
	}
}

// The report keeps the first misuse, the test's own error and the load chain.
func TestMisuseReport(t *testing.T) {
	res, err := runStubbed(t, "", "x = not opaque\ny = not host\nfail('own error')")
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := runStubbed(t, "", "opaque()"); strings.Count(fmt.Sprint(res.Error), "host stub opaque") != 1 {
		t.Errorf("one misuse is reported once: %v", res.Error)
	}
	if got := fmt.Sprint(res.Error); !strings.Contains(got, "host stub opaque") || !strings.Contains(got, "own error") || strings.Contains(got, "host stub host") {
		t.Errorf("error = %s", got)
	}
	dir, opts := stubTree(t, testStubs, map[string]string{"a.bzl": "load('b.bzl', 'x')\n", "b.bzl": "x = not opaque\n"})
	r := New(opts)
	_, err = r.RunFile(filepath.Join(dir, "t.star"), []byte("load('a.bzl', 'x')\n"))
	wantLoadError(t, err, "cannot load a.bzl: cannot load b.bzl: host stub opaque")

	// Nothing carries over from an earlier run.
	_ = r.stubs.record("earlier", "used")
	if res, err := r.RunFile(filepath.Join(dir, "t.star"), []byte("def test_x(): pass\n")); err != nil || !res.Tests[0].Passed {
		t.Errorf("%+v, %v", res, err)
	}
}

// The interpreter compares a string with anything in one step, without asking
// the other value. "Not equal" is right for every type that a stub may have.
func TestStringsNeverEqualAPlaceholder(t *testing.T) {
	res, err := runStubbed(t, "", `assert.false(opaque in ["7.0"])
assert.false(opaque in ("7.0",))
assert.fails(lambda: ["7.0"].index(opaque), "value not in list")
assert.fails(lambda: "a" % opaque, "too many arguments")
assert.fails(lambda: "%(k)s" % opaque, "requires a mapping")`)
	if err != nil || !res.Passed {
		t.Errorf("%v, %v", res.Error, err)
	}
	for _, typ := range []string{"string", "bytes", "int", "float", "bool", "NoneType", "tuple", "dict"} {
		for _, stub := range []string{"stub.value('x', type = '" + typ + "')", "stub.module('" + typ + "')"} {
			dir, opts := stubTree(t, "x = "+stub, nil)
			_, err := New(opts).RunFile(filepath.Join(dir, "t.star"), nil)
			wantLoadError(t, err, "a placeholder cannot have type \""+typ+"\": give a real value")
		}
	}
}

// Without stubs, a run keeps the functions of the language.
func TestNoStubsNoReplacements(t *testing.T) {
	names := starlark.StringDict{}
	if err := New(Options{}).loadStubs(names); err != nil || len(names) != 0 {
		t.Errorf("names = %v, %v", names, err)
	}
}

func backtrace(err error) string {
	if evalErr := (*starlark.EvalError)(nil); errors.As(err, &evalErr) {
		return evalErr.Backtrace()
	}
	return "<builtin> not known: no backtrace"
}

func TestReplacedFunctionsAddNoTracebackLine(t *testing.T) {
	for _, body := range []string{"int([])", "type()"} {
		res, err := runStubbed(t, "", body)
		if err != nil || res.Passed || strings.Contains(backtrace(res.Error), "<builtin>") {
			t.Errorf("%s: %v, %v", body, res.Error, err)
		}
	}
}

// Statements have no value, so they cannot be in the table above.
func TestStatementsWithAPlaceholderFail(t *testing.T) {
	for _, stmt := range []string{
		"opaque.x = 1", "opaque[0] = 1", "[1][opaque] = 1", "a, b = opaque", "x = [1]\nx += opaque", "x = {}\nx[opaque] = 1",
		"for _ in opaque:\n    pass", "if opaque == '7.0':\n    fail()",
	} {
		body := "def f():\n    " + strings.ReplaceAll(stmt, "\n", "\n    ") + "\nassert.fails(f)"
		if !strings.Contains(stmt, " = 1") {
			body = strings.Replace(body, "assert.fails(f)", "f()", 1)
		}
		res, err := runStubbed(t, "", body)
		if err != nil || res.Passed || !strings.Contains(fmt.Sprint(res.Error), "host stub opaque") {
			t.Errorf("%s: passed = %v, %v, %v", stmt, res.Passed, res.Error, err)
		}
	}
}

func TestMocksDoNotHidePlaceholders(t *testing.T) {
	for body, ok := range map[string]bool{
		"m = mock.wrap(opaque)\nmock.when(m).then_return(3)\nassert.eq(m(1), 3)":                                     true,
		"m = mock.wrap(opaque)\nassert.fails(lambda: m(1))":                                                          false,
		"m = mock.wrap(len)\nmock.when(m).then_return(opaque)\nassert.ne(m(1), 3)":                                   false,
		"m = mock.wrap(twice)\nmock.when(m).called_with('a').then_return(1)\nmock.when(m).then_return(2)\nm(opaque)": false,
	} {
		dir, opts := stubTree(t, testStubs, nil)
		src := "def test_x(mock):\n    " + strings.ReplaceAll(body, "\n", "\n    ") + "\n"
		res, err := New(opts).RunFile(filepath.Join(dir, "t.star"), []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Tests[0]; got.Passed != ok || !ok && !strings.Contains(fmt.Sprint(got.Error), "host stub opaque") {
			t.Errorf("%s: passed = %v, %v", body, got.Passed, got.Error)
		}
	}
}

func TestHarmlessUseOfPlaceholders(t *testing.T) {
	res, err := runStubbed(t, "def stub_type(): pass\nmy_rule = declare(1, x = opaque)\nALL = {'r': my_rule, 'o': [opaque]}", `
assert.eq(type(my_rule), "Declared")
assert.eq((type(opaque), type(other), type(declare), type(stub_type)), ("Label", "list", "builtin_function_or_method", "function"))
assert.eq((type(1), type(len), type(type), type(struct)), ("int", "builtin_function_or_method", "builtin_function_or_method", "builtin_function_or_method"))
assert.fails(lambda: type(), "got 0 arguments")
assert.fails(lambda: type(opaque, 1), "got 2 arguments")
assert.fails(lambda: type(opaque, x = 1), "does not accept keyword arguments")
assert.eq((int("ff", 16), int("7"), int(2.5), int("0x10", base = 0)), (255, 7, 2, 16))
assert.eq(type(host), "host")
assert.eq(my_rule, my_rule)
assert.false(my_rule != my_rule)
assert.true(my_rule in [my_rule])
assert.eq(ALL["r"], my_rule)
assert.true(hasattr(host, "known"))
assert.eq(host.limit, 3)
assert.eq(type(host.known()), "Declared")
assert.eq(Any(x = my_rule).x, my_rule)`)
	if err != nil || !res.Passed {
		t.Fatalf("%v %v", err, res.Error)
	}
}

func TestStubRecords(t *testing.T) {
	res, err := runStubbed(t, "", `
p = Pair(a = 1, b = [2])
assert.eq((p.a, p.b), (1, [2]))
assert.eq(p, Pair(b = [2], a = 1))
assert.ne(p, Other(a = 1, b = [2]))
assert.ne(p, struct(a = 1, b = [2]))
assert.eq((type(p), type(Pair), str(p)), ("struct", "Provider", "struct(a = 1, b = [2])"))
assert.eq((type(Made), type(new_made)), ("Provider", "RawConstructor"))
assert.eq((Made(3), Made(x = 3).x), (new_made(x = 3), 3))
assert.ne(Made(3), Any(x = 3))
assert.fails(lambda: new_made(y = 1), "unexpected field")
assert.fails(lambda: Made(3, 4), "_init")
assert.fails(lambda: Broken(), "init must return a dict, got int")
assert.false(hasattr(Pair(a = 1), "b"))
assert.eq({Pair: 1, Other: 2}[Other], 2)
assert.fails(lambda: Pair(a = 1).b, "no .b attribute")
assert.fails(lambda: Pair(c = 1), "unexpected field \"c\" (declared: a, b)")
assert.fails(lambda: Other(c = 1), "unexpected field")
assert.fails(lambda: Empty(c = 1), "unexpected field")
assert.fails(lambda: Pair(1), "positional")
assert.eq(Any(anything = 1).anything, 1)`)
	if err != nil || !res.Passed {
		t.Fatalf("%v %v", err, res.Error)
	}
}

// Misuse in setup, a fixture or teardown belongs to that test only.
func TestMisuseOutsideTheTestBody(t *testing.T) {
	for name, src := range map[string]string{
		"setup":    "def setup():\n    x = not opaque\n",
		"teardown": "def teardown():\n    x = not opaque\n",
		"fixture":  "def fixture_f():\n    return not opaque\n",
	} {
		dir, opts := stubTree(t, testStubs, nil)
		arg := ""
		if name == "fixture" {
			arg = "f"
		}
		res, err := New(opts).RunFile(filepath.Join(dir, "t.star"), []byte(src+"def test_a("+arg+"):\n    pass\n"))
		if err != nil {
			t.Fatal(err)
		}
		if res.Tests[0].Passed || !strings.Contains(fmt.Sprint(res.Tests[0].Error), "host stub opaque") {
			t.Errorf("%s: %+v", name, res.Tests[0])
		}
	}
	dir, opts := stubTree(t, testStubs, nil)
	src := "def test_a():\n    x = not opaque\ndef test_b():\n    pass\n__test_params__ = {'test_c': [{'bad': True}, {'bad': False}]}\ndef test_c(case):\n    if case['bad']:\n        x = not opaque\n"
	res := runSrc(t, filepath.Join(dir, "t.star"), src, opts)
	var passed []bool
	for _, r := range res.Tests {
		passed = append(passed, r.Passed)
	}
	if fmt.Sprint(passed) != "[false true false true]" {
		t.Errorf("passed = %v", passed)
	}
}

// A file-scoped fixture is computed again after a misuse, so that no later test
// passes on a value that came from a placeholder.
func TestMisuseInAFileFixtureFailsEveryTest(t *testing.T) {
	dir, opts := stubTree(t, testStubs, nil)
	src := "__fixture_config__ = {'f': 'file', 'l': 'file'}\ndef fixture_f():\n    return not opaque\ndef fixture_l():\n    return []\n" +
		"def test_a(f): pass\ndef test_b(f): pass\n__test_params__ = {'test_c': [{}, {}]}\ndef test_c(case, f): pass\n" +
		"def test_d(l):\n    l.append(not opaque)\ndef test_e(l):\n    assert.eq(l, [])\n"
	var passed []bool
	for _, r := range runSrc(t, filepath.Join(dir, "t.star"), src, opts).Tests {
		passed = append(passed, r.Passed)
	}
	if fmt.Sprint(passed) != "[false false false false false true]" {
		t.Errorf("passed = %v", passed)
	}
}

func TestStubFileRules(t *testing.T) {
	for _, tc := range []struct{ stubs, src, want string }{
		{testStubs, "x = _private", "undefined: _private"},
		{testStubs, "x = stub", "undefined: stub"},
		{testStubs, "x = missing_host_function()", "undefined: missing_host_function"},
		{"load('x.star', 'x')", "", "a stub file cannot load other files"},
		{"x = stub.value('x')", "", "missing argument for type"},
		{"x = stub.value('x', type = '')", "", "must not be empty"},
		{"x = stub.module('')", "", "must not be empty"},
		{"x = stub.record('')", "", "must not be empty"},
		{"x = stub.record('function')", "", "belongs to the language"},
		{"x = stub.record('P', fields = 1)", "", "fields must be a list or a dict"},
		{"x = stub.record('P', fields = [1])", "", "field names must be strings"},
		{"x = not stub.value('early', 'T')", "", "host stub early"},
		{"x = (", "", "host.stubs:1:"},
		{"L = [1]", "L.append(2)", "frozen"},
		{"\xef\xbb\xbfL = [1]", "L.append(2)", "frozen"},
	} {
		dir, opts := stubTree(t, tc.stubs, nil)
		_, err := New(opts).RunFile(filepath.Join(dir, "t.star"), []byte(tc.src+"\n"))
		wantLoadError(t, err, tc.want)
	}

	// Every type name that skytest's own values use is refused for records.
	for _, typ := range coreTypes {
		dir, opts := stubTree(t, "x = stub.record('"+typ+"')", nil)
		_, err := New(opts).RunFile(filepath.Join(dir, "t.star"), nil)
		wantLoadError(t, err, "belongs to the language")
	}
	for _, want := range []string{"bool", "struct", "string", "int"} {
		if !slices.Contains(coreTypes, want) {
			t.Errorf("coreTypes lacks %s", want)
		}
	}

	// print works in a stub file.
	dir, opts := stubTree(t, "print('from stubs')", nil)
	if res := runSrc(t, filepath.Join(dir, "t.star"), "", opts); !strings.Contains(res.Output, "from stubs") {
		t.Errorf("output = %q", res.Output)
	}

	// Later stub files see and replace the names of earlier ones.
	dir, opts = stubTree(t, "a = 1\nb = 1\n", nil)
	second := filepath.Join(dir, "second.stubs")
	writeFile(t, second, "b = a + 1\n")
	opts.Stubs = append(opts.Stubs, second)
	res := runSrc(t, filepath.Join(dir, "t.star"), "def test_x():\n    assert.eq((a, b), (1, 2))\n", opts)
	if !res.Tests[0].Passed {
		t.Error(res.Tests[0].Error)
	}
	opts.Stubs = []string{filepath.Join(dir, "gone")}
	_, err := New(opts).RunFile(filepath.Join(dir, "t.star"), nil)
	wantLoadError(t, err, "reading stubs")
	if !os.IsNotExist(unwrapAll(err)) {
		t.Errorf("error does not wrap the cause: %v", err)
	}
}

func unwrapAll(err error) error {
	for {
		inner, ok := err.(interface{ Unwrap() error })
		if !ok || inner.Unwrap() == nil || os.IsNotExist(err) {
			return err
		}
		err = inner.Unwrap()
	}
}

// Stubs stand for the host, so they are not code under test.
func TestStubsHaveNoCoverage(t *testing.T) {
	dir, opts := stubTree(t, testStubs, map[string]string{"a.bzl": "def f(): return twice(1)\n"})
	opts.Coverage = true
	r := New(opts)
	if _, err := r.RunFile(filepath.Join(dir, "t.star"), []byte("load('a.bzl', 'f')\ndef test_x(): f()\n")); err != nil {
		t.Fatal(err)
	}
	files := r.CoverageReport().Files
	if len(files) != 2 || files[filepath.Join(dir, "a.bzl")] == nil {
		t.Errorf("coverage files = %v", files)
	}
}
