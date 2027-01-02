package starcheck

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// lint runs the check "f" of checks.star on source, which is the file BUILD.
func lint(t *testing.T, checks, source string) ([]linter.Finding, error) {
	t.Helper()
	root := project(t, map[string]string{"checks.star": checks})
	rules, err := Rules(t.Context(), root, []linter.Check{{ID: "acme/f", File: "checks.star", Function: "f"}}, Options{})
	if err != nil {
		return nil, err
	}
	return run(t, rules, filepath.Join(root, "pkg", "BUILD"), source)
}

func run(t *testing.T, rules []*linter.Rule, path, source string) ([]linter.Finding, error) {
	t.Helper()
	registry := linter.NewRegistry()
	if err := registry.Register(rules...); err != nil {
		t.Fatal(err)
	}
	return linter.NewDriver(registry).RunContent(path, []byte(source))
}

func messages(findings []linter.Finding) string {
	var out []string
	for _, f := range findings {
		out = append(out, fmt.Sprintf("%d:%d %s", f.Line, f.Column, f.Message))
	}
	return strings.Join(out, "\n")
}

func TestCheckReadsTheFile(t *testing.T) {
	const checks = `
def f(ctx, file):
    ctx.report(file, "%s %s" % (file.path, file.kind))
    for loaded in file.loads():
        for symbol in loaded.symbols:
            ctx.report(symbol, "%s %s as %s" % (loaded.module, symbol.name, symbol.local))
    for call in file.calls("*_test"):
        tags = call.arg("tags")
        if tags == None:
            ctx.report(call, "%s: no tags, lacks=%s" % (call.name, call.surely_lacks("tags")))
        elif tags.kind == "list":
            ctx.report(tags, " ".join([str(item.value) for item in tags.items]))
        else:
            ctx.report(tags, "unknown %s %s %s" % (tags.kind, tags.name, tags.value))
`
	const source = `load("//d:e.bzl", b = "a")
go_test(name = "a")
go_test(**kw)
go_test(tags = ["x", -1, 0x10, True, None, y, -y])
go_test(tags = TAGS)
go_library(name = "z")
`
	got, err := lint(t, checks, source)
	if err != nil {
		t.Fatal(err)
	}
	const want = `1:1 pkg/BUILD BUILD
1:24 //d:e.bzl a as b
2:1 go_test: no tags, lacks=True
3:1 go_test: no tags, lacks=False
4:16 x -1 16 True None None None
5:16 unknown name TAGS None`
	if messages(got) != want {
		t.Errorf("findings:\n%s\nwant:\n%s", messages(got), want)
	}
	if got[0].Rule != "acme/f" || got[0].Severity != linter.SeverityWarning || got[0].Category != linter.CheckCategory {
		t.Errorf("finding = %+v", got[0])
	}
}

// A check that cannot run fails the file, so that it never passes unnoticed.
func TestCheckFailures(t *testing.T) {
	for name, test := range map[string]struct{ checks, want string }{
		"raises":        {"def f(ctx, file):\n    fail(\"boom\")\n", "boom"},
		"endless":       {"def f(ctx, file):\n    for i in range(1000000000):\n        pass\n", "too many steps"},
		"message":       {"def f(ctx, file):\n    ctx.report(file, \"\")\n", "empty"},
		"target":        {"def f(ctx, file):\n    ctx.report(ctx, \"x\")\n", "cannot report"},
		"flood":         {"def f(ctx, file):\n    for i in range(2000):\n        ctx.report(file, \"x\")\n", "more than"},
		"pattern":       {"def f(ctx, file):\n    file.calls(\"[\")\n", "bad pattern"},
		"pattern type":  {"def f(ctx, file):\n    file.calls(1)\n", "want string"},
		"blank message": {"def f(ctx, file):\n    ctx.report(file, \"\\x1b \\x00\\n\")\n", "empty"},
		"empty pattern": {"def f(ctx, file):\n    file.calls(\"\")\n", "bad pattern"},
		"no function":   {"def g(ctx, file):\n    pass\n", "no function"},
		"parameters":    {"def f(file):\n    pass\n", "must take"},
		"syntax":        {"def f(:\n", "checks.star"},
		"endless init":  {"X = [i for i in range(1000000000)]\ndef f(ctx, file):\n    pass\n", "checks.star"},
		"global state":  {"S = []\ndef f(ctx, file):\n    S.append(1)\n", "frozen"},
		"missing load":  {"load(\"no.star\", \"x\")\n", "no.star"},
		"outside":       {"load(\"../x.star\", \"x\")\n", "x.star"},
		"absolute":      {"load(\"/etc/passwd\", \"x\")\n", "relative"},
		"label":         {"load(\"//a:b.star\", \"x\")\n", "relative"},
		"loads itself":  {"load(\"checks.star\", \"x\")\n", "itself"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := lint(t, test.checks, "a()\n")
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %v, want one naming %q", err, test.want)
			}
		})
	}
}

func TestModules(t *testing.T) {
	root := project(t, map[string]string{
		"tools/lint.star":      "load(\"lib/words.star\", \"WORD\")\ndef f(ctx, file):\n    ctx.report(file, WORD)\n",
		"tools/lib/words.star": "WORD = \"shared\"\n",
	})
	checks := []linter.Check{{ID: "acme/f", File: "tools/lint.star", Function: "f", Severity: linter.SeverityError, HasSeverity: true}}
	rules, err := Rules(t.Context(), root, checks, Options{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := run(t, rules, filepath.Join(root, "a.bzl"), "")
	if err != nil || messages(got) != "1:1 shared" || got[0].Severity != linter.SeverityError {
		t.Errorf("findings %v, error %v", got, err)
	}

	outside := project(t, map[string]string{"secret.star": "def f(ctx, file):\n    pass\n"})
	if err := os.Symlink(filepath.Join(outside, "secret.star"), filepath.Join(root, "link.star")); err != nil {
		t.Skip("no symbolic links:", err)
	}
	checks[0].File = "link.star"
	if _, err := Rules(t.Context(), root, checks, Options{}); err == nil || !strings.Contains(err.Error(), "reading link.star") {
		t.Error("a link out of the project was read:", err)
	}
}

func TestCanceled(t *testing.T) {
	root := project(t, map[string]string{"c.star": "def f(ctx, file):\n    pass\n"})
	ctx, cancel := context.WithCancel(t.Context())
	rules, err := Rules(ctx, root, []linter.Check{{ID: "acme/f", File: "c.star", Function: "f"}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	registry := linter.NewRegistry()
	if err := registry.Register(rules...); err != nil {
		t.Fatal(err)
	}
	if _, err := linter.NewDriver(registry).RunContentContext(ctx, "a.bzl", nil); err == nil {
		t.Error("a canceled run succeeded")
	}
}

func TestCallsAndUnpacking(t *testing.T) {
	const checks = `
def f(ctx, file):
    for call in file.calls():
        ctx.report(call, "%r %d %s %s %s" % (call.name, len(call.args), call.has_star_args, call.has_star_kwargs, file.dialect_unsure))
    ctx.report(file, "named: %d" % len(file.calls("*")))
`
	got, err := lint(t, checks, "a(x, *y)\nb(**z)()\n")
	if err != nil {
		t.Fatal(err)
	}
	const want = `1:1 "a" 1 True False False
2:1 "" 0 False False False
2:1 "b" 0 False True False
1:1 named: 2`
	if messages(got) != want {
		t.Errorf("findings:\n%s\nwant:\n%s", messages(got), want)
	}
}

func TestReturnValueAndMessage(t *testing.T) {
	for _, result := range []string{"[\"bad\"]", "[]", "False"} {
		if _, err := lint(t, "def f(ctx, file):\n    return "+result+"\n", ""); err == nil || !strings.Contains(err.Error(), "ctx.report") {
			t.Errorf("return %s: error = %v", result, err)
		}
	}
	got, err := lint(t, "def f(ctx, file):\n    ctx.report(file, \"two\\n  lines\")\n    return None\n", "")
	if err != nil || messages(got) != "1:1 two lines" {
		t.Errorf("findings %q, error %v", messages(got), err)
	}
}

func TestSignatures(t *testing.T) {
	for _, params := range []string{"file", "ctx, file, more", "ctx, file, more=1", "ctx, **kw", "ctx, *, file", "*args", "*args, extra"} {
		if _, err := lint(t, "def f("+params+"):\n    pass\n", ""); err == nil || !strings.Contains(err.Error(), "exactly") {
			t.Errorf("def f(%s): error = %v", params, err)
		}
	}
}

// The rule itself, without the driver, which has its own checks of the context.
func TestPathsAndContext(t *testing.T) {
	root := project(t, map[string]string{"c.star": "def f(ctx, file):\n    ctx.report(file, file.path)\n", "pkg/BUILD": ""})
	t.Chdir(root)
	absolute, err := filepath.Abs("pkg/BUILD")
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{".", root} {
		rules, err := Rules(t.Context(), at, []linter.Check{{ID: "acme/f", File: "./c.star", Function: "f"}}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"pkg/BUILD", "./pkg/BUILD", absolute} {
			var got string
			// A pass of a test may have no context.
			pass := &linter.Pass{FilePath: path, Report: func(f linter.Finding) { got = f.Message }}
			if _, err := rules[0].Run(pass); err != nil || got != "pkg/BUILD" {
				t.Errorf("root %s, file %s: %q, %v", at, path, got, err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := rules[0].Run(&linter.Pass{Context: ctx}); !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v", err)
		}
		if _, err := Rules(ctx, at, []linter.Check{{ID: "acme/f", File: "c.star", Function: "f"}}, Options{}); !errors.Is(err, context.Canceled) {
			t.Errorf("loading: error = %v", err)
		}
	}
}

func TestValuesAndOutput(t *testing.T) {
	const checks = `
def f(ctx, file):
    for call in file.calls():
        value = call.arg("n")
        ctx.report(call, "\x1b[31m%s %s %s" % (value.kind, value.value, value == call.arg("n")))
`
	got, err := lint(t, checks, "a(n = -(1))\n")
	if err != nil || messages(got) != "1:1 [31mint -1 True" {
		t.Errorf("findings %q, error %v", messages(got), err)
	}
}

func TestPathThroughALink(t *testing.T) {
	root := project(t, map[string]string{"c.star": "def f(ctx, file):\n    ctx.report(file, file.path)\n", "pkg/BUILD": ""})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip("no symbolic links:", err)
	}
	rules, err := Rules(t.Context(), link, []linter.Check{{ID: "acme/f", File: "c.star", Function: "f", Doc: "two\nlines"}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rules[0].Doc != "two lines" {
		t.Errorf("doc %q", rules[0].Doc)
	}
	got, err := run(t, rules, filepath.Join(root, "pkg", "BUILD"), "")
	if err != nil || messages(got) != "1:1 pkg/BUILD" {
		t.Errorf("findings %q, error %v", messages(got), err)
	}
}

// Resolving links costs more than running a check, so one run does it once for
// each directory, however many files and checks there are.
func TestLinksAreResolvedOncePerDirectory(t *testing.T) {
	// Each worker of the driver resolves for itself.
	procs := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(procs) })
	root := project(t, map[string]string{
		"c.star":  "def f(ctx, file):\n    ctx.report(file, file.path)\n",
		"pkg/a":   "",
		"pkg/b":   "",
		"other/c": "",
	})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip("no symbolic links:", err)
	}
	var checks []linter.Check
	for _, id := range []string{"acme/a", "acme/b", "acme/c"} {
		checks = append(checks, linter.Check{ID: id, File: "c.star", Function: "f"})
	}
	rules, err := Rules(t.Context(), link, checks, Options{})
	if err != nil {
		t.Fatal(err)
	}
	resolved := map[string]int{}
	real := evalSymlinks
	t.Cleanup(func() { evalSymlinks = real })
	evalSymlinks = func(path string) (string, error) {
		resolved[path]++
		return real(path)
	}
	registry := linter.NewRegistry()
	if err := registry.Register(rules...); err != nil {
		t.Fatal(err)
	}
	result, err := linter.NewDriver(registry).Run(t.Context(), []string{
		filepath.Join(root, "pkg", "a"), filepath.Join(root, "pkg", "b"), filepath.Join(root, "other", "c"),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, finding := range result.Findings {
		if !strings.HasSuffix(filepath.ToSlash(finding.FilePath), "/"+finding.Message) {
			t.Errorf("%s: path %q", finding.FilePath, finding.Message)
		}
		got[finding.Message]++
	}
	if each := map[string]int{"pkg/a": 3, "pkg/b": 3, "other/c": 3}; !maps.Equal(got, each) || len(result.Errors) != 0 {
		t.Errorf("findings %v, errors %v", got, result.Errors)
	}
	want := map[string]int{link: 1, filepath.Join(root, "pkg"): 1, filepath.Join(root, "other"): 1}
	if !maps.Equal(resolved, want) {
		t.Errorf("resolved %v, want %v", resolved, want)
	}
}

func TestChecksOfTwoRootsSeeTheirOwnPaths(t *testing.T) {
	const check = "def f(ctx, file):\n    ctx.report(file, file.path)\n"
	root := project(t, map[string]string{"c.star": check, "pkg/c.star": check, "pkg/BUILD": ""})
	var rules []*linter.Rule
	for id, at := range map[string]string{"acme/outer": root, "acme/inner": filepath.Join(root, "pkg")} {
		loaded, err := Rules(t.Context(), at, []linter.Check{{ID: id, File: "c.star", Function: "f"}}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		rules = append(rules, loaded...)
	}
	findings, err := run(t, rules, filepath.Join(root, "pkg", "BUILD"), "")
	got := map[string]string{}
	for _, finding := range findings {
		got[finding.Rule] = finding.Message
	}
	if want := map[string]string{"acme/outer": "pkg/BUILD", "acme/inner": "BUILD"}; err != nil || !maps.Equal(got, want) {
		t.Errorf("findings %v, error %v", got, err)
	}
}

func TestCheckSeesFunctions(t *testing.T) {
	const checks = `
def f(ctx, file):
    for d in file.defs():
        params = ["%s%s=%s%s" % (p.name, "!" if p.required else "", p.default.value if p.default else "-", " kw" if p.keyword_only else "") for p in d.params]
        ctx.report(d, "%s line %d doc=%r params=%s args=%s kwargs=%s" % (d.name, d.line, d.docstring, params, d.varargs.name if d.varargs else "-", d.kwargs.name if d.kwargs else "-"))
        ctx.report(d, "calls " + " ".join([c.name for c in d.calls()]))
        ctx.report(d, "native " + " ".join([c.name for c in d.calls("native.*")]))
        if d.param("name"):
            ctx.report(d.param("name"), "has name")
`
	const source = `load("x.bzl", "y")

def _impl(ctx):
    pass

def macro(
        name,
        srcs = ["a"],
        n = 1,
        *args,
        visibility,
        x = y(),
        **kwargs):
    # A comment before the docstring.
    """Makes it."""

    def inner():
        native.cc_library(name = name)

    [z(s) for s in srcs]
    other()

def bare(a, *, **name):
    "doc"

if True:
    pass
`
	got, err := lint(t, checks, source)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`3:1 _impl line 3 doc=None params=["ctx!=-"] args=- kwargs=-`,
		`3:1 calls`,
		`3:1 native`,
		`6:1 macro line 6 doc="Makes it." params=["name!=-", "srcs=None", "n=1", "visibility!=- kw", "x=None kw"] args=args kwargs=kwargs`,
		`6:1 calls native.cc_library z other`,
		`6:1 native native.cc_library`,
		`7:9 has name`,
		`23:1 bare line 23 doc="doc" params=["a!=-"] args=- kwargs=name`,
		`23:1 calls`,
		`23:1 native`,
	}
	if messages(got) != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", messages(got), strings.Join(want, "\n"))
	}
	// A finding about a function marks its "def name", not the whole body.
	if first := got[0]; first.EndLine != 3 || first.EndColumn != 10 {
		t.Errorf("end %d:%d", first.EndLine, first.EndColumn)
	}
	// What a function calls is what the file calls.
	const same = `
def f(ctx, file):
    for d in file.defs():
        for c in d.calls("g"):
            ctx.report(c, str(c in file.calls("g")))
`
	got, err = lint(t, same, "def a():\n    g()\n")
	if err != nil || messages(got) != "2:5 True" {
		t.Errorf("findings %q, error %v", messages(got), err)
	}
}

func TestOddFunctions(t *testing.T) {
	const checks = `
def f(ctx, file):
    for d in file.defs():
        ctx.report(d, "%r %s" % (d.docstring, [(p.name, p.keyword_only, p.required) for p in d.params]))
`
	got, err := lint(t, checks, "def   spaced(*, x: int, y: str = \"a\", **kw: dict):\n    (\"Doc.\")\n")
	want := `1:1 "Doc." [("x", True, True), ("y", True, False)]`
	if err != nil || messages(got) != want || got[0].EndLine != 1 || got[0].EndColumn != 13 {
		t.Errorf("findings %q, end %v, error %v", messages(got), got, err)
	}
}

// fixed is source after one pass of the fixes of the check.
func fixed(t *testing.T, checks, source string) string {
	t.Helper()
	root := project(t, map[string]string{"checks.star": checks})
	rules, err := Rules(t.Context(), root, []linter.Check{{ID: "acme/f", File: "checks.star", Function: "f"}}, Options{Fixes: true})
	if err != nil {
		t.Fatal(err)
	}
	findings, err := run(t, rules, filepath.Join(root, "pkg", "BUILD"), source)
	if err != nil {
		t.Fatal(err)
	}
	var fixes []*linter.Replacement
	for _, finding := range findings {
		fixes = append(fixes, finding.Replacement)
	}
	after, _, _ := linter.ApplyFixes([]byte(source), fixes)
	if !linter.KeepsProgram("BUILD", []byte(source), after) {
		t.Errorf("the fix breaks the file: %q", after)
	}
	return string(after)
}

func TestSetArg(t *testing.T) {
	const checks = `
def f(ctx, file):
    for c in file.calls("t"):
        ctx.report(c, "size", fix = ctx.edit.set_arg(c, "size", repr("small")))
`
	for _, test := range []struct{ before, after string }{
		{`t()`, `t(size = "small")`},
		{`t(name = "a")`, `t(name = "a", size = "small")`},
		{`t(name = "a",)`, `t(name = "a", size = "small")`},
		{`t(size = "big", name = "a")`, `t(size = "small", name = "a")`},
		{"t(\n    name = \"é\",\n)\n", "t(\n    name = \"é\",\n    size = \"small\",\n)\n"},
		{"t(\n    name = \"a\"  # why, not\n)\n", "t(\n    name = \"a\",  # why, not\n    size = \"small\",\n)\n"},
		{"t(\n    name = \"a\",  # why\n    # more\n)\n", "t(\n    name = \"a\",  # why\n    # more\n    size = \"small\",\n)\n"},
		{"t(\r\n    name = \"a\",\r\n)\r\n", "t(\r\n    name = \"a\",\r\n    size = \"small\",\r\n)\r\n"},
		{"t(name = \"a\",\n  deps = [\n  ])", "t(name = \"a\",\n  deps = [\n  ], size = \"small\")"},
		{"def m(x: int):\n    t(name = \"a\")\n", "def m(x: int):\n    t(name = \"a\", size = \"small\")\n"},
		{"\ufefft(name = \"a\")", "\ufefft(name = \"a\", size = \"small\")"},
		// A value that the check cannot see may give the size.
		{`t("a")`, `t("a")`},
		{`t("a", size = "big")`, `t("a", size = "small")`},
		{`t(*a, size = "big", **kw)`, `t(*a, size = "small", **kw)`},
		// A lone carriage return ends a line for Starlark only.
		{"t(size = 1 # keep\r+ 2\n)", "t(size = 1 # keep\r+ 2\n)"},
		// The old value has a comment.
		{"t(size = (\n    1  # why\n))", "t(size = (\n    1  # why\n))"},
		{`t(*a)`, `t(*a)`},
		{`t(name = "a", **kw)`, `t(name = "a", **kw)`},
	} {
		if got := fixed(t, checks, test.before); got != test.after {
			t.Errorf("fix of %q:\n got %q\nwant %q", test.before, got, test.after)
		}
	}
}

func TestReplaceAndBadFixes(t *testing.T) {
	got := fixed(t, `
def f(ctx, file):
    for c in file.calls("t"):
        ctx.report(c.arg("size"), "size", fix = ctx.edit.replace(c.arg("size"), '"small"'))
`, `t(size = "big")`)
	if got != `t(size = "small")` {
		t.Errorf("replace gave %q", got)
	}
	for _, body := range []string{
		`ctx.edit.set_arg(c, "a b", "1")`,
		`ctx.edit.set_arg(c, "a", "1 # no")`,
		`ctx.edit.set_arg(c, "a", "1, b = 2")`,
		`ctx.edit.set_arg(c, "a", "1\nevil()")`,
		`ctx.edit.set_arg(c, "a", "")`,
		`ctx.edit.set_arg(c, "a", "(1 #\r), b = (2\n)")`,
		`ctx.edit.set_arg(c, "a", "(1  # c\n)")`,
		`ctx.edit.set_arg(c, "a", "[1,,2]")`,
		`ctx.edit.set_arg(c, "if", "1")`,
		`ctx.edit.set_arg(c, "a", "'\u202e'")`,
		`ctx.edit.replace(c, "a() # no")`,
		`ctx.edit.replace(c, "x")`,
		`ctx.edit.replace(c.arg("size"), "(a)")`,
		`ctx.edit.replace(c.arg("size"), "a # no")`,
		`ctx.edit.replace(c, "a()\nb()")`,
		`ctx.edit.set_arg(c.arg("size"), "a", "1")`,
		`ctx.edit.replace(file, "1")`,
		`ctx.report(c, "m", fix = "x")`,
		`ctx.report(ctx.edit, "m")`,
	} {
		checks := "def f(ctx, file):\n    for c in file.calls(\"t\"):\n        " + body + "\n"
		if _, err := lint(t, checks, `t(size = "big")`); err == nil {
			t.Errorf("%s: no error", body)
		}
	}
	// Without Fixes, a finding has no fix.
	findings, err := lint(t, `
def f(ctx, file):
    for c in file.calls("t"):
        ctx.report(c, "size", fix = ctx.edit.set_arg(c, "size", "1"))
`, `t()`)
	if err != nil || len(findings) != 1 || findings[0].Replacement != nil {
		t.Errorf("findings %v, error %v", findings, err)
	}
}

func TestFixConflicts(t *testing.T) {
	const two = `
def f(ctx, file):
    for c in file.calls("t"):
        ctx.report(c, "a", fix = ctx.edit.set_arg(c, "size", "1"))
        ctx.report(c, "b", fix = ctx.edit.set_arg(c, "size", "2"))
`
	// Only one of two fixes of a call is made in a pass.
	if got := fixed(t, two, "t(\n    name = \"a\",\n)\n"); strings.Count(got, "size") != 1 {
		t.Errorf("fixes gave %q", got)
	}
	for _, test := range []struct{ body, before, after string }{
		{`ctx.edit.replace(c.arg("v"), "a + b")`, `t(v = x) * 2`, `t(v = a + b) * 2`},
		{`ctx.edit.replace(c.arg("v"), "(a, b)")`, `t(v = x)`, `t(v = (a, b))`},
	} {
		checks := "def f(ctx, file):\n    for c in file.calls(\"t\"):\n        ctx.report(c, \"m\", fix = " + test.body + ")\n"
		if got := fixed(t, checks, test.before); got != test.after {
			t.Errorf("%s gave %q, want %q", test.body, got, test.after)
		}
	}
}

func TestOutputOfAStrangerIsInert(t *testing.T) {
	const hostile = `"a\x1b]0;x\x07\r\n\u00a0::error::forged\u202e ##[add-mask]x ##vso[task]"`
	var printedText string
	for _, checks := range []string{
		"def f(ctx, file):\n    fail(" + hostile + ")\n",
		"fail(" + hostile + ")\ndef f(ctx, file):\n    pass\n",
		"def f(ctx, file):\n    print(" + hostile + ")\n",
	} {
		root := project(t, map[string]string{"checks.star": checks})
		rules, err := Rules(t.Context(), root, []linter.Check{{ID: "acme/f", File: "checks.star", Function: "f"}},
			Options{Print: func(message string) { printedText = message }})
		if err == nil {
			_, err = run(t, rules, filepath.Join(root, "BUILD"), "x()\n")
		}
		said := printedText
		if err != nil {
			said = err.Error()
		}
		if !strings.Contains(said, "forged") || strings.ContainsAny(said, "\x1b\x07\r\u202e") || strings.Contains("\n"+said, "\n::") ||
			strings.Contains("\n"+said, "\n\u00a0::") || strings.Contains(said, "##[") || strings.Contains(said, "##vso[") {
			t.Errorf("%q said %q", checks, said)
		}
		printedText = ""
	}
}

func TestOutputNamesAreInert(t *testing.T) {
	root := project(t, map[string]string{"checks.star": "def f(ctx, file):\n    pass\n"})
	_, err := Rules(t.Context(), root, []linter.Check{{ID: "acme/f", File: "c\x1b[2J\n::error::x.star", Function: "f"}}, Options{})
	if err == nil || strings.Contains(err.Error(), "\x1b") || strings.Contains(err.Error(), "\n::") {
		t.Errorf("error %q", err)
	}
	findings, err := lint(t, "def f(ctx, file):\n    ctx.report(file, \"##[error]x\")\n", "x()\n")
	if err != nil || len(findings) != 1 || strings.Contains(findings[0].Message, "##[") {
		t.Errorf("findings %v, error %v", findings, err)
	}
}

func TestRulesRejectsInvalidCheckFilePaths(t *testing.T) {
	root := project(t, map[string]string{"c.star": "def f(ctx, file):\n    pass\n"})
	for _, bad := range []string{"", ".", "./", "sub/..", "C:/c.star", `a\..\c.star`} {
		_, err := Rules(t.Context(), root, []linter.Check{{ID: "acme/f", File: bad, Function: "f"}}, Options{})
		if err == nil || !strings.Contains(err.Error(), "must be a path below the directory") {
			t.Errorf("File=%q: err = %v, want invalid path error", bad, err)
		}
	}
}
