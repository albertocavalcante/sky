package checker

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func checkWithCodeAndSeverity(t *testing.T, opts Options, filename, src, code string, wantSev Severity) []Diagnostic {
	t.Helper()

	diags, err := New(opts).CheckFile(filename, []byte(src))
	if err != nil {
		t.Fatalf("CheckFile(%q) failed: %v", filename, err)
	}

	var matched []Diagnostic
	for _, d := range diags {
		if d.Code != code {
			continue
		}
		if d.Severity != wantSev {
			t.Errorf("%s: got severity %v, want %v (%s)", code, d.Severity, wantSev, d.Message)
		}
		if !d.Pos.IsValid() || !d.End.IsValid() {
			t.Errorf("%s: invalid span Pos=%v End=%v", code, d.Pos, d.End)
		}
		matched = append(matched, d)
	}

	return matched
}

func checkWithCode(t *testing.T, opts Options, filename, src, code string) []Diagnostic {
	t.Helper()
	return checkWithCodeAndSeverity(t, opts, filename, src, code, SeverityError)
}

func assertSingleBugDiag(t *testing.T, opts Options, filename, src, code string, wantSev Severity, wantSub string) {
	t.Helper()

	diags := checkWithCodeAndSeverity(t, opts, filename, src, code, wantSev)
	if len(diags) != 1 {
		t.Fatalf("%s (%s): got %d diagnostics (%v), want 1", filename, code, len(diags), diags)
	}
	if wantSub != "" && !strings.Contains(diags[0].Message, wantSub) {
		t.Errorf("%s (%s): message %q does not contain %q", filename, code, diags[0].Message, wantSub)
	}
}

func assertHasBugDiag(t *testing.T, opts Options, filename, src, code, wantSub string) {
	t.Helper()

	diags := checkWithCode(t, opts, filename, src, code)
	if len(diags) == 0 {
		t.Fatalf("%s (%s): expected at least one diagnostic, got none", filename, code)
	}
	if !strings.Contains(diags[0].Message, wantSub) {
		t.Errorf("%s (%s): message %q does not contain %q", filename, code, diags[0].Message, wantSub)
	}
}

func assertNoBugDiags(t *testing.T, opts Options, filename, src, code string, wantSev Severity) {
	t.Helper()

	if diags := checkWithCodeAndSeverity(t, opts, filename, src, code, wantSev); len(diags) != 0 {
		t.Errorf("%s (%s): expected no diagnostics, got: %v", filename, code, diags)
	}
}

// --- A1: format-percent-mismatch ---

func TestFormatPercentMismatch_Positive(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantSub string
	}{
		{
			name:    "too few tuple operands",
			src:     `x = "%s %d" % ("a",)` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "too many tuple operands",
			src:     `x = "%s" % ("a", "b")` + "\n",
			wantSub: "expects 1 argument, got 2",
		},
		{
			name:    "empty tuple with placeholder",
			src:     `x = "%s" % ()` + "\n",
			wantSub: "expects 1 argument, got 0",
		},
		{
			name:    "scalar with two placeholders",
			src:     `x = "%s %s" % "only_one"` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "int scalar with two placeholders",
			src:     `x = "%d %d" % 42` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "negative int scalar with two placeholders",
			src:     `x = "%d %d" % -42` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "float scalar with zero placeholders",
			src:     `x = "no placeholders" % 1.5` + "\n",
			wantSub: "expects 0 arguments, got 1",
		},
		{
			name:    "escaped percent only with scalar operand",
			src:     `x = "100%%" % 1` + "\n",
			wantSub: "expects 0 arguments, got 1",
		},
		{
			name:    "list literal is single operand not unpacked",
			src:     `x = "%s %s" % ["a", "b"]` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "dict literal is single operand",
			src:     `x = "%s %s" % {"a": 1, "b": 2}` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "bool literal is single operand",
			src:     `x = "%s %s" % True` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "None is single operand",
			src:     `x = "%s %s" % None` + "\n",
			wantSub: "expects 2 arguments, got 1",
		},
		{
			name:    "mapping key rejected even with dict literal",
			src:     `x = "%(name)s" % {"name": "a"}` + "\n",
			wantSub: "mapping key",
		},
		{
			name: "mapping key rejected even with unknown variable rhs",
			src: dedent(`
				def f(d):
				    return "%(name)s" % d
			`),
			wantSub: "mapping key",
		},
		{
			name: "trailing percent rejected even with unknown variable rhs",
			src: dedent(`
				def f(v):
				    return "abc%" % v
			`),
			wantSub: "incomplete '%' format specifier",
		},
		{
			name:    "unsupported verb %i (rejected by Bazel)",
			src:     `x = "%i" % 42` + "\n",
			wantSub: `unsupported format specifier "%i"`,
		},
		{
			name:    "unsupported verb %c (rejected by Bazel)",
			src:     `x = "%c" % 65` + "\n",
			wantSub: `unsupported format specifier "%c"`,
		},
		{
			name:    "unsupported width modifier %5d",
			src:     `x = "%5d" % 42` + "\n",
			wantSub: `unsupported format specifier "%5"`,
		},
		{
			name:    "unsupported precision %.2f",
			src:     `x = "%.2f" % 1.5` + "\n",
			wantSub: `unsupported format specifier "%."`,
		},
		{
			name:    "unsupported zero-pad flag %05d",
			src:     `x = "%05d" % 42` + "\n",
			wantSub: `unsupported format specifier "%0"`,
		},
		{
			name: "unsupported verb %q with unknown rhs",
			src: dedent(`
				def f(v):
				    return "%q" % v
			`),
			wantSub: `unsupported format specifier "%q"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertSingleBugDiag(t, DefaultOptions(), "test.bzl", tc.src, "format-percent-mismatch", SeverityError, tc.wantSub)
		})
	}
}

func TestFormatPercentMismatch_Negative(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "all Bazel-verified percent verbs",
			src: dedent(`
				x = "%s %r %d %o %x %X %e %E %f %F %g %G %%" % (
				    "a", "b", 1, 2, 3, 4, 1.0, 2.0, 3.0, 4.0, 5.0, 6.0,
				)
			`),
		},
		{
			name: "escaped percent with empty tuple",
			src:  `x = "100%%" % ()` + "\n",
		},
		{
			name: "single placeholder with scalar",
			src:  `x = "%s" % "hello"` + "\n",
		},
		{
			name: "single placeholder with dict literal",
			src:  `x = "%s" % {"k": 1}` + "\n",
		},
		{
			name: "single placeholder with list literal",
			src:  `x = "%s" % [1, 2, 3]` + "\n",
		},
		{
			name: "single placeholder with 1-tuple containing tuple",
			src:  `x = "%s" % ((1, 2),)` + "\n",
		},
		{
			name: "unknown variable rhs skipped for operand count",
			src: dedent(`
				def f(args):
				    return "%s %d" % args
			`),
		},
		{
			name: "unknown call rhs skipped for operand count",
			src: dedent(`
				def get_pair():
				    return (1, 2)
				x = "%s %s" % get_pair()
			`),
		},
		{
			name: "binary tuple concat rhs skipped",
			src:  `x = "%s %s" % (("a",) + ("b",))` + "\n",
		},
		{
			name: "shadowed True treated as unknown variable",
			src: dedent(`
				def f():
				    True = (1, 2)
				    return "%s %s" % True
			`),
		},
		{
			name: "non-string modulo arithmetic",
			src:  `x = 10 % 3` + "\n",
		},
		{
			name: "dynamic format string variable",
			src: dedent(`
				def f(fmt):
				    return fmt % (1, 2)
			`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertNoBugDiags(t, DefaultOptions(), "test.bzl", tc.src, "format-percent-mismatch", SeverityError)
		})
	}
}

func TestFormatPercentMismatch_Span(t *testing.T) {
	src := `x = "%s %s" % ("only",)` + "\n"

	diags := checkWithCode(t, DefaultOptions(), "test.bzl", src, "format-percent-mismatch")
	if len(diags) != 1 {
		t.Fatalf("got %d diagnostics, want 1", len(diags))
	}

	got := diags[0]
	if got.Pos.Line != 1 || got.Pos.Col != 5 || got.End.Line != 1 || got.End.Col != 24 {
		t.Errorf("span = %d:%d-%d:%d, want 1:5-1:24", got.Pos.Line, got.Pos.Col, got.End.Line, got.End.Col)
	}
}

// --- A2: format-method-mismatch ---

func TestFormatMethodMismatch_Positive(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantSub string
	}{
		{
			name:    "auto placeholder missing positional arg",
			src:     `x = "{}".format()` + "\n",
			wantSub: "requires 1 positional argument, got 0",
		},
		{
			name:    "two auto placeholders with one arg",
			src:     `x = "{} {}".format(1)` + "\n",
			wantSub: "requires 2 positional arguments, got 1",
		},
		{
			name:    "numbered placeholder out of range",
			src:     `x = "{2}".format(1, 2)` + "\n",
			wantSub: "placeholder {2} out of range for 2 positional arguments",
		},
		{
			name:    "named placeholder missing kwarg",
			src:     `x = "{name}".format(other=1)` + "\n",
			wantSub: `placeholder "name" has no matching keyword argument`,
		},
		{
			name:    "named placeholder given only positional arg",
			src:     `x = "{name}".format("val")` + "\n",
			wantSub: `placeholder "name" has no matching keyword argument`,
		},
		{
			name:    "multiple missing named placeholders",
			src:     `x = "{a} {b}".format()` + "\n",
			wantSub: `placeholders "a", "b" have no matching keyword arguments`,
		},
		{
			name:    "mixing auto then manual",
			src:     `x = "{} {0}".format(1, 2)` + "\n",
			wantSub: "cannot mix automatic '{}' and manual numbered placeholders",
		},
		{
			name:    "mixing manual then auto",
			src:     `x = "{0} {}".format(1, 2)` + "\n",
			wantSub: "cannot mix automatic '{}' and manual numbered placeholders",
		},
		{
			name:    "python format spec rejected",
			src:     `x = "{:.2f}".format(1.5)` + "\n",
			wantSub: "format specifiers are not supported",
		},
		{
			name: "python format spec rejected even with star args",
			src: dedent(`
				def f(a, k):
				    return "{0:d}".format(*a, **k)
			`),
			wantSub: "format specifiers are not supported",
		},
		{
			name:    "attribute access rejected",
			src:     `x = "{obj.field}".format(obj=1)` + "\n",
			wantSub: "attribute access is not supported",
		},
		{
			name:    "index access rejected",
			src:     `x = "{arr[0]}".format(arr=[1])` + "\n",
			wantSub: "index access is not supported",
		},
		{
			name:    "unmatched open brace",
			src:     `x = "{".format()` + "\n",
			wantSub: "unmatched '{'",
		},
		{
			name:    "unmatched close brace",
			src:     `x = "}".format()` + "\n",
			wantSub: "single '}'",
		},
		{
			name:    "escaped open brace followed by lone close brace",
			src:     `x = "{{}".format()` + "\n",
			wantSub: "single '}'",
		},
		{
			name:    "valid field followed by lone close brace",
			src:     `x = "{}}".format(1)` + "\n",
			wantSub: "single '}'",
		},
		{
			name:    "nested replacement fields",
			src:     `x = "{a{b}}".format(a=1, b=2)` + "\n",
			wantSub: "nested replacement fields",
		},
		{
			name:    "negative positional index",
			src:     `x = "{-1}".format(1)` + "\n",
			wantSub: "negative positional index",
		},
		{
			name: "star args skips positional but still checks missing named",
			src: dedent(`
				def f(a):
				    return "{} {missing}".format(*a)
			`),
			wantSub: `placeholder "missing" has no matching keyword argument`,
		},
		{
			name: "kwargs skips named but still checks missing positional",
			src: dedent(`
				def f(k):
				    return "{} {name}".format(**k)
			`),
			wantSub: "requires 1 positional argument, got 0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertSingleBugDiag(t, DefaultOptions(), "test.bzl", tc.src, "format-method-mismatch", SeverityError, tc.wantSub)
		})
	}
}

func TestFormatMethodMismatch_Negative(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "auto positional",
			src:  `x = "{} {}".format(1, 2)` + "\n",
		},
		{
			name: "manual numbered reused",
			src:  `x = "{0} {0} {1}".format("a", "b")` + "\n",
		},
		{
			name: "leading zero numbered index",
			src:  `x = "{01}".format("a", "b")` + "\n",
		},
		{
			name: "named kwargs",
			src:  `x = "{a} {b}".format(a=1, b=2)` + "\n",
		},
		{
			name: "auto mixed with named",
			src:  `x = "{} {name}".format(1, name="ok")` + "\n",
		},
		{
			name: "manual mixed with named",
			src:  `x = "{0} {name}".format(1, name="ok")` + "\n",
		},
		{
			name: "extra unused positional and keyword args allowed",
			src:  `x = "{0}".format(1, 2, extra=3)` + "\n",
		},
		{
			name: "escaped braces",
			src:  `x = "{{}} {{{}}}".format(1)` + "\n",
		},
		{
			name: "star args suppresses positional check",
			src: dedent(`
				def f(a):
				    return "{} {}".format(*a)
			`),
		},
		{
			name: "kwargs suppresses named check",
			src: dedent(`
				def f(k):
				    return "{a} {b}".format(**k)
			`),
		},
		{
			name: "non-literal receiver skipped",
			src: dedent(`
				def f(s):
				    return s.format(1)
			`),
		},
		{
			name: "non-format method skipped",
			src:  `x = "{".split()` + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertNoBugDiags(t, DefaultOptions(), "test.bzl", tc.src, "format-method-mismatch", SeverityError)
		})
	}
}

// --- A5: type-compare-nonstring ---

func TestTypeCompareNonString_Positive(t *testing.T) {
	bazelOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)

	cases := []struct {
		name    string
		opts    Options
		src     string
		wantSub string
	}{
		{
			name: "type(x) == list",
			opts: DefaultOptions(),
			src: dedent(`
				def f(x):
				    return type(x) == list
			`),
			wantSub: `comparing with list is always False (use == "list")`,
		},
		{
			name: "type(x) != dict",
			opts: DefaultOptions(),
			src: dedent(`
				def f(x):
				    return type(x) != dict
			`),
			wantSub: `comparing with dict is always True (use != "dict")`,
		},
		{
			name: "reversed str == type(x)",
			opts: DefaultOptions(),
			src: dedent(`
				def f(x):
				    return str == type(x)
			`),
			wantSub: `comparing with str is always False (use == "string")`,
		},
		{
			name: "reversed None != type(x)",
			opts: DefaultOptions(),
			src: dedent(`
				def f(x):
				    return None != type(x)
			`),
			wantSub: `comparing with None is always True`,
		},
		{
			name: "all scalar builtins int/bool/tuple/set/float",
			opts: DefaultOptions(),
			src: dedent(`
				def f(x):
				    return type(x) == int or type(x) == bool or type(x) == tuple or type(x) == set or type(x) == float
			`),
			wantSub: "comparing with",
		},
		{
			name: "bazel predeclared depset",
			opts: bazelOpts,
			src: dedent(`
				def f(x):
				    return type(x) == depset
			`),
			wantSub: `comparing with depset is always False (use == "depset")`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertHasBugDiag(t, tc.opts, "test.bzl", tc.src, "type-compare-nonstring", tc.wantSub)
		})
	}
}

func TestTypeCompareNonString_Negative(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "comparing with string literal",
			src: dedent(`
				def f(x):
				    return type(x) == "list"
			`),
		},
		{
			name: "comparing type with type",
			src: dedent(`
				def f(x, y):
				    return type(x) == type(y)
			`),
		},
		{
			name: "comparing with string variable",
			src: dedent(`
				def f(x, expected):
				    return type(x) == expected
			`),
		},
		{
			name: "shadowed type function as param",
			src: dedent(`
				def f(type, x):
				    return type(x) == list
			`),
		},
		{
			name: "shadowed type function as local def",
			src: dedent(`
				def type(x):
				    return x
				def f(x):
				    return type(x) == None
			`),
		},
		{
			name: "shadowed list variable",
			src: dedent(`
				def f(x):
				    list = "list"
				    return type(x) == list
			`),
		},
		{
			name: "shadowed depset variable",
			src: dedent(`
				def f(x):
				    depset = "depset"
				    return type(x) == depset
			`),
		},
		{
			name: "non-equality operator",
			src: dedent(`
				def f(x):
				    return type(x) < "z"
			`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertNoBugDiags(t, DefaultOptions(), "test.bzl", tc.src, "type-compare-nonstring", SeverityError)
		})
	}
}

// --- A7: unhashable-element ---

func TestUnhashableElement_Positive(t *testing.T) {
	bazelOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)

	cases := []struct {
		name    string
		opts    Options
		src     string
		wantSub string
	}{
		{
			name:    "list literal as dict key",
			opts:    DefaultOptions(),
			src:     `x = {[1, 2]: "a"}` + "\n",
			wantSub: "unhashable list literal cannot be used as a dict key",
		},
		{
			name:    "dict literal as dict key",
			opts:    DefaultOptions(),
			src:     `x = {{"k": 1}: "a"}` + "\n",
			wantSub: "unhashable dict literal cannot be used as a dict key",
		},
		{
			name:    "list literal inside set([...])",
			opts:    DefaultOptions(),
			src:     `x = set([[1, 2]])` + "\n",
			wantSub: "unhashable list literal cannot be an element of set",
		},
		{
			name:    "dict literal inside set([...])",
			opts:    DefaultOptions(),
			src:     `x = set([{"k": 1}])` + "\n",
			wantSub: "unhashable dict literal cannot be an element of set",
		},
		{
			name:    "list literal inside bazel depset([...])",
			opts:    bazelOpts,
			src:     `x = depset([[1, 2]])` + "\n",
			wantSub: "unhashable list literal cannot be an element of depset",
		},
		{
			name:    "dict literal inside bazel depset(direct=[...])",
			opts:    bazelOpts,
			src:     `x = depset(direct=[{"a": 1}])` + "\n",
			wantSub: "unhashable dict literal cannot be an element of depset",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertSingleBugDiag(t, tc.opts, "test.bzl", tc.src, "unhashable-element", SeverityError, tc.wantSub)
		})
	}
}

func TestUnhashableElement_Negative(t *testing.T) {
	bazelOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)

	cases := []struct {
		name string
		opts Options
		src  string
	}{
		{
			name: "hashable dict keys with list/dict values",
			opts: DefaultOptions(),
			src:  `x = {"a": [1, 2], (1, 2): {"k": "v"}}` + "\n",
		},
		{
			name: "hashable set elements",
			opts: DefaultOptions(),
			src:  `x = set([1, "a", (1, 2)])` + "\n",
		},
		{
			name: "hashable depset elements",
			opts: bazelOpts,
			src:  `x = depset(["a", "b"], transitive=[])` + "\n",
		},
		{
			name: "shadowed set function",
			opts: DefaultOptions(),
			src: dedent(`
				def set(xs):
				    return xs
				x = set([[1]])
			`),
		},
		{
			name: "shadowed depset function",
			opts: bazelOpts,
			src: dedent(`
				def depset(xs):
				    return xs
				x = depset([{"a": 1}])
			`),
		},
		{
			name: "other function taking nested list",
			opts: DefaultOptions(),
			src:  `x = list([[1, 2]])` + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertNoBugDiags(t, tc.opts, "test.bzl", tc.src, "unhashable-element", SeverityError)
		})
	}
}

// --- A3: frozen-global-mutation ---

func TestFrozenGlobalMutation_Positive(t *testing.T) {
	bazelOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)

	cases := []struct {
		name    string
		opts    Options
		src     string
		wantSub string
	}{
		{
			name: "list append in exported def",
			opts: DefaultOptions(),
			src: dedent(`
				G = []

				def add_item(x):
				    G.append(x)
			`),
			wantSub: `cannot mutate frozen module-level list "G" via .append()`,
		},
		{
			name: "list extend/insert/pop/remove/clear",
			opts: DefaultOptions(),
			src: dedent(`
				G = list()

				def mutate():
				    G.extend([1])
				    G.insert(0, 2)
				    G.pop()
				    G.remove(2)
				    G.clear()
			`),
			wantSub: `cannot mutate frozen module-level list "G"`,
		},
		{
			name: "dict subscript assignment in post-freeze def",
			opts: DefaultOptions(),
			src: dedent(`
				CACHE = {}

				def record(k, v):
				    CACHE[k] = v
			`),
			wantSub: `cannot mutate frozen module-level dict "CACHE" via subscript assignment`,
		},
		{
			name: "dict nested subscript assignment",
			opts: DefaultOptions(),
			src: dedent(`
				CACHE = {"a": {}}

				def record(k, v):
				    CACHE["a"][k] = v
			`),
			wantSub: `cannot mutate frozen module-level dict "CACHE" via subscript assignment`,
		},
		{
			name: "dict update/setdefault/popitem",
			opts: DefaultOptions(),
			src: dedent(`
				D = dict()

				def mutate():
				    D.update({"a": 1})
				    D.setdefault("b", 2)
				    D.popitem()
			`),
			wantSub: `cannot mutate frozen module-level dict "D"`,
		},
		{
			name: "set add and discard",
			opts: DefaultOptions(),
			src: dedent(`
				S = set()

				def mutate(x):
				    S.add(x)
				    S.discard(x)
			`),
			wantSub: `cannot mutate frozen module-level set "S"`,
		},
		{
			name: "bazel rule implementation callback is post-freeze",
			opts: bazelOpts,
			src: dedent(`
				_SEEN = []

				def _impl(ctx):
				    _SEEN.append(ctx.label)
				    return []

				my_rule = rule(implementation = _impl)
			`),
			wantSub: `cannot mutate frozen module-level list "_SEEN" via .append()`,
		},
		{
			name: "callbacks next to a helper call are post-freeze",
			opts: bazelOpts,
			src: dedent(`
				_SEEN = []

				def _attrs(extra):
				    return dict(extra)

				def _default(name):
				    _SEEN.append(name)

				def _impl(ctx):
				    pass

				my_rule = rule(
				    implementation = _impl,
				    attrs = {"a": attr.label(default = _default)} | _attrs({}),
				)
			`),
			wantSub: `cannot mutate frozen module-level list "_SEEN" via .append()`,
		},
		{
			name: "helper called only by another post-freeze def",
			opts: DefaultOptions(),
			src: dedent(`
				_ITEMS = []

				def _helper(x):
				    _ITEMS.append(x)

				def public_api(x):
				    _helper(x)
			`),
			wantSub: `cannot mutate frozen module-level list "_ITEMS" via .append()`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertHasBugDiag(t, tc.opts, "test.bzl", tc.src, "frozen-global-mutation", tc.wantSub)
		})
	}
}

func TestFrozenGlobalMutation_Negative(t *testing.T) {
	bazelOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	bazelBuildOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBUILD)
	buck2Opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzlBuck)

	cases := []struct {
		name     string
		opts     Options
		filename string
		src      string
	}{
		{
			name:     "direct top-level mutation before freeze",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []
				G.append(1)
			`),
		},
		{
			name:     "def directly called at top level (init-reachable)",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []

				def _init():
				    G.append(1)

				_init()
			`),
		},
		{
			name:     "def transitively called from top level (init-reachable)",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = {}

				def _populate(k, v):
				    G[k] = v

				def _setup():
				    _populate("a", 1)

				_setup()
			`),
		},
		{
			name:     "def called from default parameter expression at load time",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []

				def _init():
				    G.append(1)
				    return 1

				def fn(x = _init()):
				    return x
			`),
		},
		{
			name:     "cyclic init-reachable defs terminate cleanly",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []

				def _a(n):
				    if n > 0:
				        _b(n - 1)

				def _b(n):
				    G.append(n)
				    _a(n)

				_a(1)
			`),
		},
		{
			name:     "read-only access to global container",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = {"a": [1, 2]}

				def read(k):
				    _ = G.get(k)
				    _ = G.keys()
				    _ = G.values()
				    _ = G.items()
				    copy = dict(G)
				    copy["b"] = 3
				    return G["a"][0]
			`),
		},
		{
			name:     "local variable shadows global",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []

				def foo():
				    G = []
				    G.append(1)
				    return G
			`),
		},
		{
			name:     "parameter shadows global",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []

				def foo(G):
				    G.append(1)
				    return G
			`),
		},
		{
			name:     "shadowed list builtin at top level",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				def list():
				    return None

				G = list()

				def foo():
				    G.append(1)
			`),
		},
		{
			name:     "global rebound to non-container in rebind-allowing dialect",
			opts:     buck2Opts,
			filename: "test.bzl",
			src: dedent(`
				def make_obj():
				    return None

				G = []
				G = make_obj()

				def foo():
				    G.append(1)
			`),
		},
		{
			name:     "BUILD file with no defs",
			opts:     bazelBuildOpts,
			filename: "BUILD.bazel",
			src: dedent(`
				G = []
				G.append("a")
			`),
		},
		{
			name:     "top-level function passed to assert.fails",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = [0]

				def mutate():
				    G[0] = 1

				assert.fails(mutate, "err")
			`),
		},
		{
			name:     "top-level function referenced as callback argument",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []

				def run(fn):
				    fn()

				def mutate():
				    G.append(1)

				run(mutate)
			`),
		},
		{
			name:     "function passed to a helper inside rule()",
			opts:     bazelOpts,
			filename: "test.bzl",
			src: dedent(`
				G = []

				def _note(name):
				    G.append(name)
				    return name

				def _build(on_attr, names):
				    return {on_attr(n): attr.string() for n in names}

				r = rule(implementation = lambda ctx: [], attrs = _build(_note, ["a"]))
			`),
		},
		{
			name:     "function passed to a loaded helper inside rule()",
			opts:     bazelOpts,
			filename: "test.bzl",
			src: dedent(`
				load("//:build.bzl", "build")

				G = []

				def _note(name):
				    G.append(name)
				    return name

				r = rule(implementation = lambda ctx: [], attrs = build(_note, ["a"]))
			`),
		},
		{
			name:     "key function inside rule()",
			opts:     bazelOpts,
			filename: "test.bzl",
			src: dedent(`
				G = []

				def _note(name):
				    G.append(name)
				    return name

				r = rule(implementation = lambda ctx: [], attrs = {n: attr.string() for n in sorted(["b", "a"], key = _note)})
			`),
		},
		{
			name:     "function passed to a helper inside rule() in a function",
			opts:     bazelOpts,
			filename: "test.bzl",
			src: dedent(`
				G = []

				def _note(name):
				    G.append(name)
				    return name

				def _build(on_attr):
				    return {on_attr("a"): attr.string()}

				def _make():
				    return rule(implementation = lambda ctx: [], attrs = _build(_note))

				r = _make()
			`),
		},
		{
			name:     "function called to get the helper inside rule()",
			opts:     bazelOpts,
			filename: "test.bzl",
			src: dedent(`
				G = []

				def _pick():
				    G.append("pick")
				    return dict

				r = rule(implementation = lambda ctx: [], attrs = _pick()(a = attr.string()))
			`),
		},
		{
			name:     "top-level function stored in list before freeze",
			opts:     DefaultOptions(),
			filename: "test.bzl",
			src: dedent(`
				G = []

				def mutate():
				    G.append(1)

				hooks = [mutate]
			`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertNoBugDiags(t, tc.opts, tc.filename, tc.src, "frozen-global-mutation", SeverityError)
		})
	}
}

// --- Dialect-aware format grammar: Bazel vs plain starlark-go (.star) ---

func TestFormatDialectGrammar(t *testing.T) {
	bazelOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	starOpts := OptionsFor(predeclared.Provider{}, "starlark", filekind.KindStarlark)

	t.Run("percent verbs and mapping keys allowed in .star and rejected in .bzl", func(t *testing.T) {
		cases := []struct {
			name    string
			src     string
			wantBzl string
		}{
			{
				name:    "percent %i",
				src:     `x = "%i" % 42` + "\n",
				wantBzl: `unsupported format specifier "%i"`,
			},
			{
				name:    "percent %c",
				src:     `x = "%c" % 65` + "\n",
				wantBzl: `unsupported format specifier "%c"`,
			},
			{
				name:    "mapping placeholder %(name)s with dict",
				src:     `x = "A %(foo)d %(bar)s Z" % {"foo": 123, "bar": "hi"}` + "\n",
				wantBzl: "mapping key",
			},
			{
				name: "mapping placeholder with unknown variable",
				src: dedent(`
					def f(d):
					    return "%(name)s" % d
				`),
				wantBzl: "mapping key",
			},
			{
				name:    "unused dict RHS with zero placeholders",
				src:     `x = "A" % {"unused": 123}` + "\n",
				wantBzl: "expects 0 arguments, got 1",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertSingleBugDiag(t, bazelOpts, "test.bzl", tc.src, "format-percent-mismatch", SeverityError, tc.wantBzl)
				assertNoBugDiags(t, starOpts, "test.star", tc.src, "format-percent-mismatch", SeverityWarning)
			})
		}
	})

	t.Run("percent invalid mapping or verb still warned in .star", func(t *testing.T) {
		cases := []struct {
			name    string
			src     string
			wantSub string
		}{
			{
				name:    "mapping placeholder with non-dict literal",
				src:     `x = "%(name)s" % (1, 2)` + "\n",
				wantSub: "requires a dict argument",
			},
			{
				name:    "unterminated mapping key",
				src:     `x = "%(name" % {"name": 1}` + "\n",
				wantSub: "incomplete mapping key",
			},
			{
				name:    "unsupported verb %v in .star",
				src:     `x = "%v" % 1` + "\n",
				wantSub: `unsupported format specifier "%v"`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertSingleBugDiag(t, starOpts, "test.star", tc.src, "format-percent-mismatch", SeverityWarning, tc.wantSub)
			})
		}
	})

	t.Run("str.format conversion suffixes !s and !r allowed in .star and rejected in .bzl", func(t *testing.T) {
		cases := []struct {
			name string
			src  string
		}{
			{name: "auto !s", src: `x = "{!s}".format("b")` + "\n"},
			{name: "auto !r", src: `x = "{!r}".format("b")` + "\n"},
			{name: "named !r", src: `x = "{x!r}".format(x = "b")` + "\n"},
			{name: "numbered !s", src: `x = "{0!s}".format("b")` + "\n"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertSingleBugDiag(t, bazelOpts, "test.bzl", tc.src, "format-method-mismatch", SeverityError, "conversion suffixes are not supported")
				assertNoBugDiags(t, starOpts, "test.star", tc.src, "format-method-mismatch", SeverityWarning)
			})
		}
	})

	t.Run("str.format invalid conversions and missing args still warned in .star", func(t *testing.T) {
		cases := []struct {
			name    string
			src     string
			wantSub string
		}{
			{
				name:    "unknown conversion !a",
				src:     `x = "{x!a}".format(x = 1)` + "\n",
				wantSub: `unsupported conversion "!a"`,
			},
			{
				name:    "empty conversion !",
				src:     `x = "{x!}".format(x = 1)` + "\n",
				wantSub: `unsupported conversion "!"`,
			},
			{
				name:    "missing positional for {!s}",
				src:     `x = "{!s}".format()` + "\n",
				wantSub: "requires 1 positional argument, got 0",
			},
			{
				name:    "missing kwarg for {x!r}",
				src:     `x = "{x!r}".format(y = 1)` + "\n",
				wantSub: `placeholder "x" has no matching keyword argument`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assertSingleBugDiag(t, starOpts, "test.star", tc.src, "format-method-mismatch", SeverityWarning, tc.wantSub)
			})
		}
	})
}

// --- assert.fails(...) suppression ---

func TestCategoryA_AssertFailsSuppressed(t *testing.T) {
	opts := DefaultOptions()
	opts.Predeclared["assert"] = true

	src := dedent(`
		G = []

		assert.fails(lambda: "%d %d" % 1, "not enough")
		assert.fails(lambda: "%v" % 1, "unknown conversion")
		assert.fails(lambda: "{}".format(), "out of range")
		assert.fails(lambda: "{a.b}".format(1), "not supported")
		assert.fails(lambda: {[1, 2]: "a"}, "unhashable")
		assert.fails(lambda: set([{}]), "unhashable")

		def test_frozen():
		    assert.fails(lambda: G.append(1), "frozen")
	`)

	for _, filename := range []string{"test.bzl", "test.star"} {
		t.Run(filename, func(t *testing.T) {
			diags, err := New(opts).CheckFile(filename, []byte(src))
			if err != nil {
				t.Fatalf("CheckFile(%q) failed: %v", filename, err)
			}

			for _, d := range diags {
				switch d.Code {
				case "format-percent-mismatch", "format-method-mismatch", "unhashable-element", "frozen-global-mutation", "type-compare-nonstring":
					t.Errorf("unexpected Category A diagnostic inside assert.fails: %+v", d)
				}
			}
		})
	}
}

// --- Dialect-aware severity: Bazel (SeverityError) vs non-Bazel (SeverityWarning) ---

func TestCategoryA_DialectSeverity(t *testing.T) {
	bazelOpts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	starOpts := OptionsFor(predeclared.Provider{}, "starlark", filekind.KindStarlark)

	rules := []struct {
		code string
		src  string
	}{
		{
			code: "format-percent-mismatch",
			src:  `x = "%s %d" % ("a",)` + "\n",
		},
		{
			code: "format-method-mismatch",
			src:  `x = "{}".format()` + "\n",
		},
		{
			code: "type-compare-nonstring",
			src: dedent(`
				def f(x):
				    return type(x) == list
			`),
		},
		{
			code: "unhashable-element",
			src:  `x = {[1, 2]: "a"}` + "\n",
		},
		{
			code: "frozen-global-mutation",
			src: dedent(`
				G = []

				def add(x):
				    G.append(x)
			`),
		},
	}

	for _, tc := range rules {
		t.Run(tc.code, func(t *testing.T) {
			assertSingleBugDiag(t, bazelOpts, "test.bzl", tc.src, tc.code, SeverityError, "")
			assertSingleBugDiag(t, starOpts, "test.star", tc.src, tc.code, SeverityWarning, "")
		})
	}

	t.Run("explicit Bazel dialect aliases emit SeverityError", func(t *testing.T) {
		const src = `x = "%s %d" % ("a",)` + "\n"
		for _, dialect := range []string{"bazel", "bzl", "build", "workspace", "bzlmod", "scl"} {
			t.Run(dialect, func(t *testing.T) {
				opts := DefaultOptions()
				opts.Dialect = dialect
				assertSingleBugDiag(t, opts, "test.star", src, "format-percent-mismatch", SeverityError, "")
			})
		}
	})

	t.Run("explicit non-Bazel dialect emits SeverityWarning even on .bzl", func(t *testing.T) {
		opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl)
		assertSingleBugDiag(t, opts, "test.bzl", `x = "%s %d" % ("a",)`+"\n", "format-percent-mismatch", SeverityWarning, "")
	})
}
