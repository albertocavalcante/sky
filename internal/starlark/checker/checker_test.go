package checker

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

func TestChecker_UndefinedName(t *testing.T) {
	src := `
def foo():
    return bar  # bar is not defined
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	if len(diags) == 0 {
		t.Fatal("expected at least one diagnostic for undefined 'bar'")
	}

	found := false
	for _, d := range diags {
		if d.Code == "undefined" && strings.Contains(d.Message, "bar") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected diagnostic about undefined 'bar', got: %v", diags)
	}
}

// Two checks report the second b of each call, and unused variables come from a map.
func TestChecker_SameOrderInEachRun(t *testing.T) {
	var src strings.Builder
	src.WriteString("def g(a):\n    return a\n")
	for i := range 40 {
		fmt.Fprintf(&src, "\ndef f%d(x):\n    u%d = 1\n    g(x, b = 1, b = 2)\n", i, i)
	}
	run := func() []string {
		diags, err := New(DefaultOptions()).CheckFile("a.bzl", []byte(src.String()))
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, d := range diags {
			lines = append(lines, fmt.Sprintf("%d:%d %s: %s", d.Pos.Line, d.Pos.Col, d.Code, d.Message))
		}
		return lines
	}
	first := run()
	if len(first) != 40*4 {
		t.Fatalf("%d diagnostics, want 4 for each function:\n%s", len(first), strings.Join(first[:min(8, len(first))], "\n"))
	}
	for range 10 {
		if again := run(); !slices.Equal(first, again) {
			t.Fatal("the order changed between two runs")
		}
	}
}

func TestChecker_UnusedVariable(t *testing.T) {
	src := `
def foo():
    x = 1  # x is never used
    return 42
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	found := false
	for _, d := range diags {
		if d.Code == "unused" && strings.Contains(d.Message, "x") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected diagnostic about unused 'x', got: %v", diags)
	}
}

func TestChecker_UnderscoreIgnored(t *testing.T) {
	src := `
def foo():
    _ = 1       # _ is conventionally unused
    _unused = 2  # _prefixed is conventionally unused
    return 42
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	for _, d := range diags {
		if d.Code == "unused" {
			t.Errorf("unexpected unused diagnostic: %v", d)
		}
	}
}

func TestChecker_ValidCode(t *testing.T) {
	src := `
def greet(name):
    return "Hello, " + name

message = greet("World")
print(message)
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	// Filter out any non-error diagnostics for this test
	var errors []Diagnostic
	for _, d := range diags {
		if d.Severity == SeverityError {
			errors = append(errors, d)
		}
	}

	if len(errors) > 0 {
		t.Errorf("expected no errors for valid code, got: %v", errors)
	}
}

func TestChecker_ParseError(t *testing.T) {
	src := `
def foo(
    # missing closing paren and body
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	if len(diags) == 0 {
		t.Fatal("expected at least one diagnostic for parse error")
	}

	found := false
	for _, d := range diags {
		if d.Code == "parse-error" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected parse-error diagnostic, got: %v", diags)
	}
}

func TestChecker_Predeclared(t *testing.T) {
	src := `
# Use a predeclared name that wouldn't normally exist
result = custom_builtin(42)
`
	opts := DefaultOptions()
	opts.Predeclared["custom_builtin"] = true

	c := New(opts)
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	// Should not report custom_builtin as undefined
	for _, d := range diags {
		if d.Code == "undefined" && strings.Contains(d.Message, "custom_builtin") {
			t.Errorf("custom_builtin should be predeclared, but got: %v", d)
		}
	}
}

func TestChecker_NestedScopes(t *testing.T) {
	src := `
def outer():
    x = 1
    def inner():
        return x  # captures x from outer scope
    return inner()
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	// Should not report x as undefined (it's captured from outer scope)
	for _, d := range diags {
		if d.Code == "undefined" && strings.Contains(d.Message, "x") {
			t.Errorf("x should be captured from outer scope, but got: %v", d)
		}
	}
}

func TestChecker_LoadStatement(t *testing.T) {
	// Load statements create bindings at global scope
	src := `
load("module.star", "foo", bar = "baz")
result = foo() + bar
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}

	// Should not report foo or bar as undefined
	for _, d := range diags {
		if d.Code == "undefined" {
			if strings.Contains(d.Message, "foo") || strings.Contains(d.Message, "bar") {
				t.Errorf("loaded names should be defined, but got: %v", d)
			}
		}
	}
}

func TestResult_Counts(t *testing.T) {
	r := Result{
		Diagnostics: []Diagnostic{
			{Severity: SeverityError, Code: "e1"},
			{Severity: SeverityWarning, Code: "w1"},
			{Severity: SeverityError, Code: "e2"},
			{Severity: SeverityInfo, Code: "i1"},
		},
	}

	if !r.HasErrors() {
		t.Error("HasErrors() should return true")
	}
	if got := r.ErrorCount(); got != 2 {
		t.Errorf("ErrorCount() = %d, want 2", got)
	}
	if got := r.WarningCount(); got != 1 {
		t.Errorf("WarningCount() = %d, want 1", got)
	}
}

func TestChecker_LambdaParamsNotReportedUnused(t *testing.T) {
	src := `
def foo():
    f = lambda unused, d=1, *args, **kw: 1
    return f
`
	c := New(DefaultOptions())
	diags, err := c.CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}
	for _, d := range diags {
		if d.Code == "unused" {
			t.Errorf("unexpected unused diagnostic: %v", d)
		}
	}
}

// Warnings alone must not make a run fail.
func TestResult_WarningsAreNotErrors(t *testing.T) {
	r := Result{Diagnostics: []Diagnostic{{Severity: SeverityWarning}, {Severity: SeverityWarning}, {Severity: SeverityInfo}}}
	if r.HasErrors() {
		t.Error("HasErrors() = true for warnings only")
	}
	if got := r.ErrorCount(); got != 0 {
		t.Errorf("ErrorCount() = %d, want 0", got)
	}
	if got := r.WarningCount(); got != 2 {
		t.Errorf("WarningCount() = %d, want 2", got)
	}
}

// A universal name missing from the defaults is reported as undefined in
// valid code.
func TestDefaultOptions_EveryUniversalNameResolves(t *testing.T) {
	for name := range starlark.Universe {
		if diags := checkSrc(t, "_x = "+name+"\n"); len(diags) != 0 {
			t.Errorf("%s: %v", name, diags)
		}
	}
}

// BenchmarkCheckerManyUnknownNames measures both repeated and distinct misses
// against a growing set of file globals.
func BenchmarkCheckerManyUnknownNames(b *testing.B) {
	for _, distinct := range []bool{false, true} {
		for _, count := range []int{750, 1500, 3000} {
			name := "repeated"
			if distinct {
				name = "distinct"
			}
			b.Run(fmt.Sprintf("%s/%d", name, count), func(b *testing.B) {
				var src strings.Builder
				for i := range count {
					unknown := "unknown"
					if distinct {
						unknown = fmt.Sprintf("unknown%d", i)
					}
					fmt.Fprintf(&src, "def f%d(x):\n    return %s(x)\n\n", i, unknown)
				}
				input := []byte(src.String())
				checker := New(DefaultOptions())
				b.ReportAllocs()
				b.SetBytes(int64(len(input)))
				var diagnostics []Diagnostic
				var err error
				for b.Loop() {
					diagnostics, err = checker.CheckFile("big.bzl", input)
					if err != nil {
						b.Fatal(err)
					}
				}
				// Reject a fast path that stopped reporting unresolved calls.
				misses := 0
				for _, d := range diagnostics {
					if d.Code == "undefined" {
						misses++
					}
				}
				if misses != count {
					b.Fatalf("got %d undefined names, want %d", misses, count)
				}
			})
		}
	}
}

func TestStructuredSuggestionUsesOriginalRuneRange(t *testing.T) {
	src := "\ufeffdef greet(name):\n    return \"é\" + nam\n"
	diags, err := New(DefaultOptions()).CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if d.Code != "undefined" {
			continue
		}
		if d.Pos.Line != 2 || d.Pos.Col != 18 || d.End.Col != 21 {
			t.Fatalf("range = %v-%v", d.Pos, d.End)
		}
		if d.Suggestion == nil || d.Suggestion.Expected != "nam" || d.Suggestion.Replacement != "name" || d.Suggestion.Applicability != "review" {
			t.Fatalf("suggestion = %+v", d.Suggestion)
		}
		return
	}
	t.Fatalf("missing undefined diagnostic: %+v", diags)
}

func TestSourceRangeRejectsMissingOrStalePositions(t *testing.T) {
	sourceMatches := func(src []byte, start, end syntax.Position, expected string) bool {
		c := sourceCursor{rest: src, line: 1, col: 1}
		return c.matches(start, end, expected)
	}
	file := "test.star"
	other := "other.star"
	src := []byte("é nam")
	start := syntax.MakePosition(&file, 1, 3)
	for _, end := range []syntax.Position{
		start,
		syntax.MakePosition(&file, 1, 99),
		syntax.MakePosition(&file, 2, 1),
		syntax.MakePosition(&other, 1, 4),
	} {
		if sourceMatches(src, start, end, "nam") {
			t.Errorf("invalid range %v-%v matched", start, end)
		}
	}
	if !sourceMatches(src, start, syntax.MakePosition(&file, 1, 6), "nam") {
		t.Error("valid rune range did not match")
	}
	for _, newline := range []string{"\r", "\r\n", "\n"} {
		if !sourceMatches([]byte("first"+newline+"é nam"), syntax.MakePosition(&file, 2, 3), syntax.MakePosition(&file, 2, 6), "nam") {
			t.Errorf("line ending %q did not match", newline)
		}
	}
}

func TestSuggestionsStayInScope(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
	}{
		{"unresolved", "def f():\n    return foo + boo + goo\n", ""},
		{"sibling", "def g(boo): return boo\ndef f(): return boo + goo\n", ""},
		{"local", "def g(): return boo\ndef f(boo): return goo\n", "boo"},
		{"closure", "def f(boo): return lambda: goo\n", "boo"},
		{"default", "def f(boo): return lambda x=goo: x\n", "boo"},
		{"default outside body", "def f(): return lambda boo=boo+goo: boo\n", ""},
		{"outer iterable", "def f(): return [boo for boo in boo+goo]\n", ""},
		{"comprehension", "x = [goo for boo in []]\n", "boo"},
		{"outside comprehension", "def f(): return [boo for boo in []] + boo + goo\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.ReportUnused = false
			ds, err := New(opts).CheckFile("example.star", []byte(tc.src))
			if err != nil || len(ds) == 0 {
				t.Fatalf("CheckFile = %v, %v", ds, err)
			}
			d := ds[len(ds)-1]
			want := "undefined: goo"
			var suggestion *Suggestion
			if tc.want != "" {
				want += " (did you mean " + tc.want + "?)"
				suggestion = &Suggestion{Expected: "goo", Replacement: tc.want, Applicability: "review"}
			}
			if d.Code != "undefined" || d.Severity != SeverityError || d.Message != want ||
				(d.Suggestion == nil) != (suggestion == nil) || suggestion != nil && *d.Suggestion != *suggestion {
				t.Fatalf("got %v with %+v, want %q with %+v", d, d.Suggestion, want, suggestion)
			}
		})
	}
}

func checkSrc(t *testing.T, src string) []Diagnostic {
	t.Helper()

	diags, err := New(DefaultOptions()).CheckFile("test.star", []byte(src))
	if err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}
	return diags
}

func TestChecker_ChrOrdSetDefined(t *testing.T) {
	src := `x = chr(65)
y = ord("A")
z = set([1])
`
	for _, d := range checkSrc(t, src) {
		if d.Code == "undefined" {
			t.Errorf("unexpected undefined: %v", d)
		}
	}
}

func TestChecker_ClosureCaptureNotUnused(t *testing.T) {
	src := `def f(p):
    x = 1
    def g():
        return x
    return g
`
	for _, d := range checkSrc(t, src) {
		if d.Code == "unused" {
			t.Errorf("unexpected unused: %v", d)
		}
	}
}

// A plain reassignment writes the variable; it must not count as a read.
func TestChecker_ReassignedButNeverReadIsUnused(t *testing.T) {
	srcs := map[string]string{
		"simple": `def f():
    x = 1
    x = 2
`,
		"tuple": `def f():
    x = 1
    x, y = 2, 3
    return y
`,
		"loop var": `def f(xs):
    x = 1
    for x in xs:
        pass
`,
	}

	for name, src := range srcs {
		t.Run(name, func(t *testing.T) {
			var found bool
			for _, d := range checkSrc(t, src) {
				if d.Code == "unused" && d.Message == `local variable "x" is assigned but never used` {
					found = true
				}
			}
			if !found {
				t.Errorf("expected unused diagnostic for x in:\n%s", src)
			}
		})
	}
}

// Any read of the name still counts, including augmented assignment and
// subscript stores, which read the variable first.
func TestChecker_ReassignedAndReadNotUnused(t *testing.T) {
	srcs := []string{
		`def f():
    x = 1
    x = 2
    return x
`,
		`def f():
    x = 1
    x += 1
`,
		`def f():
    x = []
    x[0] = 1
`,
		`def f():
    x = 1
    x = x + 1
    return x
`,
	}

	for _, src := range srcs {
		for _, d := range checkSrc(t, src) {
			if d.Code == "unused" {
				t.Errorf("unexpected unused %v in:\n%s", d, src)
			}
		}
	}
}

func TestChecker_ParamsAndLoopVarsNotUnused(t *testing.T) {
	src := `def f(a, b=1, *args, **kw):
    for i in range(3):
        pass
    return [1 for j in range(2)]
`
	for _, d := range checkSrc(t, src) {
		if d.Code == "unused" {
			t.Errorf("unexpected unused: %v", d)
		}
	}
}

func TestIssue215OptionsAndUnused(t *testing.T) {
	opts := DefaultOptions()
	opts.Predeclared["host"] = true
	c := New(opts)
	delete(opts.Predeclared, "host")

	src := `host()
def f():
    def inner(): pass
    inner = 1
`
	diags, err := c.CheckFile("x.star", []byte(src))
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range diags {
		if d.Code == "undefined" {
			t.Errorf("options alias: %+v", d)
		}
		if d.Code == "unused" && d.End == d.Pos {
			t.Errorf("empty range: %+v", d)
		}
	}

	found := false
	for _, d := range diags {
		if d.Code == "unused" && strings.Contains(d.Message, "inner") {
			found = true
		}
	}
	if !found {
		t.Errorf("unused nested binding missed: %+v", diags)
	}
}

func TestIssue215FileOptionsAndLoadDiagnostics(t *testing.T) {
	opts := DefaultOptions()
	opts.FileOptions = &syntax.FileOptions{Set: true, TopLevelControl: true}
	c := New(opts)
	opts.FileOptions.TopLevelControl = false

	src := `load("//:defs.bzl", "unused")
for x in [1]:
    print(x)
`
	got, err := c.CheckFile("BUILD", []byte(src))
	if err != nil {
		t.Fatal(err)
	}

	found := false
	for _, d := range got {
		if d.Severity == SeverityError {
			t.Errorf("unexpected error: %+v", d)
		}
		if d.Code == "unused" && strings.Contains(d.Message, "loaded symbol") {
			found = true
			if d.End == d.Pos {
				t.Error("missing end")
			}
		}
	}
	if !found {
		t.Errorf("missing unused load: %+v", got)
	}
}

func TestIssue215UndefinedDiagnosticEnd(t *testing.T) {
	got := checkSrc(t, "missing\n")
	if len(got) != 1 || got[0].Code != "undefined" || got[0].End.Col-got[0].Pos.Col != int32(len("missing")) {
		t.Fatalf("diagnostics = %+v", got)
	}
}

func TestCheckFileAcceptsLeadingBOM(t *testing.T) {
	for _, d := range checkSrc(t, "\ufeffx = 1\n") {
		if d.Code == "parse-error" {
			t.Fatalf("BOM produced parse error: %+v", d)
		}
	}
}

func TestBOMDiagnosticColumns(t *testing.T) {
	diags := checkSrc(t, "\ufeffmissing\nother_missing\n")
	if len(diags) != 2 {
		t.Fatalf("diagnostics=%+v", diags)
	}
	if diags[0].Pos.Col != 2 || diags[0].End.Col != 9 || diags[1].Pos.Col != 1 {
		t.Fatalf("diagnostics=%+v", diags)
	}
}
