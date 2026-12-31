package checker

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/annotation/annotationtest"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func check(t *testing.T, opts Options, src string) []string {
	t.Helper()
	diags, err := New(opts).CheckFile("f.bzl", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, d := range diags {
		found = append(found, fmt.Sprintf("%d:%d %s %s: %s", d.Pos.Line, d.Pos.Col, d.Severity, d.Code, d.Message))
	}
	return found
}

func TestAnnotationsByDialect(t *testing.T) {
	const src = "def g(x: str) -> str:\n    y: str = x\n    return y\n"
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
		in      string // the end of the message, or "" if annotations are allowed
	}{
		{"buck2", filekind.KindBzl, ""},
		{"buck2", filekind.KindBzlBuck, ""},
		{"buck2", filekind.KindBUCK, "build files of the buck2 dialect"},
		{"bazel", filekind.KindBzl, ""},
		{"bazel", filekind.KindScl, ".scl files of the bazel dialect"},
		{"bazel", filekind.KindBUILD, "BUILD files of the bazel dialect"},
		{"starlark", filekind.KindStarlark, "the starlark dialect"},
		{"unknown", filekind.KindStarlark, "this file"},
	} {
		var want []string
		if tc.in != "" {
			want = []string{"1:8 error parse-error: type annotations are not allowed in " + tc.in}
		}
		if got := check(t, OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind), src); !slices.Equal(got, want) {
			t.Errorf("%s %s: got %q, want %q", tc.dialect, tc.kind, got, want)
		}
	}
	// The three places of an annotation are recognized, and nothing else is.
	for src, want := range map[string]string{
		"\n\ndef f() -> int:\n    pass\n": "3:9 error parse-error: type annotations are not allowed in this file",
		"é = 1\né : int = 1\n":            "2:3 error parse-error: type annotations are not allowed in this file",
		"y = = 1\nx: int = 1\n":           "1:5 error parse-error: got '=', want primary expression",
		"x: int = 1\ny = = 1\n":           "1:2 error parse-error: type annotations are not allowed in this file",
		"y = lambda x: int: 1\n":          "1:19 error parse-error: got ':', want newline",
	} {
		if got := check(t, DefaultOptions(), src); !slices.Equal(got, []string{want}) {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
	// A byte order mark moves the first line only.
	if got := check(t, DefaultOptions(), "\ufeffx: int = 1\n"); !strings.HasPrefix(got[0], "1:3 ") {
		t.Errorf("byte order mark: got %q", got)
	}
}

func TestNamesInAnnotations(t *testing.T) {
	opts := DefaultOptions()
	opts.Types = builtins.ResolvedTypes
	const load = "load(\"a.bzl\", \"Loaded\")\n"
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{load + "def f(x: Loaded): pass\n", nil},
		{load + "def f() -> Loaded | None: pass\n", nil},
		{load + "X: list[Loaded] = []\n", nil},
		{load + "def f():\n    x: dict[str, Loaded.T] = {}\n    return x\n", nil},
		{load + "def f(Loaded: int): pass\n", []string{`1:16 warning unused: loaded symbol "Loaded" is never used`}},
		{"def f(x: strr): pass\n", []string{"1:10 error undefined: undefined: strr (did you mean str?)"}},
		{"def f(*args: a, **kwargs: list[b]) -> c: pass\n", []string{"1:14 error undefined: undefined: a", "1:32 error undefined: undefined: b", "1:39 error undefined: undefined: c"}},
		{load + "def f(a):\n    if a:\n        return 1\n    else:\n        x: Loaded = 1\n        return x\n", nil},
		{"Later = str\ndef f(x: Later): pass\n", nil},
		// A type belongs to the scope around the function.
		{"def f(T, x: T): pass\n", []string{"1:13 error undefined: undefined: T"}},
		{"def f(str, x: str): pass\n", nil},
		{"def f():\n    x: int = 1\n", []string{`2:5 warning unused: local variable "x" is assigned but never used`}},
		// Buck2 knows only the names of the module in a type.
		{"def f(t):\n    x: t = 1\n    return x\n", []string{`2:8 error invalid-type: the local variable "t" cannot be used in a type annotation`}},
		{"def f(t):\n    def g(x: list[t]):\n        return t\n    return g\n", []string{`2:19 error invalid-type: the local variable "t" cannot be used in a type annotation`}},
		{"def f(t):\n    def g():\n        x: t = 1\n        return x\n    return g\n", []string{`3:12 error invalid-type: the local variable "t" cannot be used in a type annotation`}},
		{load + "def f():\n    def g(x: Loaded): return x\n    return g\n", nil},
		{"def f(x: \"str\", y: strr): pass\n", []string{"1:10 error invalid-type: a string is not allowed in a type annotation", "1:20 error undefined: undefined: strr (did you mean str?)"}},
		{"x: int\n", []string{"1:7 error parse-error: want '=' and a value after a type annotation"}},
	} {
		if got := check(t, opts, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%q:\ngot  %q\nwant %q", tc.src, got, tc.want)
		}
	}
	open := opts.WithEnvironment(builtins.Environment{Openness: builtins.Open})
	if got := check(t, open, "def f(x: Host): pass\n"); len(got) != 1 || !strings.Contains(got[0], "warning unknown-name") {
		t.Errorf("open environment: got %q", got)
	}
}

// The accepted sources are accepted by the parser and resolver of Bazel 9.4.0 with
// the default flags, and it refuses the others.
func TestBazelAnnotations(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
	const load = "load(\"a.bzl\", \"T\")\n"
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{"def f(x: Unknown.a[1], *a: \"str\", b: g(1), **c: 1 if x else 2) -> [d for d in e]:\n    return x, a, b, c\n", nil},
		{"x: tuple[int, ...] = 1\n", nil},
		{"x: (int, str) = 1\n", nil},
		{"def f(x: (), y: ( ) = 1) -> ():\n    z: () = 1\n    return x, y, z\n", nil},
		{"y = cast((), 1)\n", nil},
		{"def f(t):\n    x: t = 1\n    return x\n", nil},
		{"x: int\n", nil},
		{"def f():\n    x: int\n    x = 1\n    return x\n", nil},
		{"def f(a):\n    if a: x: int = 1; y: int\n    else: x = y = 2\n    return x\n", []string{"3:18 error parse-error: got '=', want newline"}},
		{"type A = list[int]; y = 1\ntype B[T, U,] = dict[T, U]\n", nil},
		{"type A = int; y = unknown\n", []string{"1:19 warning unknown-name: undefined: unknown"}},
		{"type = 1\ny = type\n", nil},
		{"def f[T, U](x: T) -> U:\n    return x\n", nil},
		{"y = cast(tuple[Unknown, ...], cast(list[...], 1))\n", nil},
		{load + "def f[T2]() -> T: pass\n", nil},
		{load + "type A = T\n", nil},
		{load + "y = cast(T, 1)\n", nil},
		{load + "x: T\n", nil},
		{load + "x: int = 1\n", []string{`1:16 warning unused: loaded symbol "T" is never used`}},
		{"y = cast(int, unknown)\n", []string{"1:15 warning unknown-name: undefined: unknown"}},
		{"def f(x: int = unknown): return x\n", []string{"1:16 warning unknown-name: undefined: unknown"}},
		{"def f[T](x): return x, T\n", []string{"1:24 warning unknown-name: undefined: T"}},
		{"type A = int\ny = A\n", []string{"2:5 warning unknown-name: undefined: A"}},
		{"x: int\nx = 1\n", []string{"2:1 error resolve-error: cannot reassign global x declared at 1:1"}},
		{"def f(a):\n    a.b: int = 1\n", []string{"2:8 error invalid-type: a type annotation is not allowed on anything but a single name"}},
		{"def f(a):\n    a[0]: int\n", []string{"2:9 error invalid-type: a type annotation is not allowed on anything but a single name"}},
		{"def f(x):\n    x: int += 1\n", []string{"2:6 error invalid-type: a type annotation is not allowed on an augmented assignment"}},
		{"def f():\n    type A = int\n", []string{"2:5 error invalid-type: a type statement is not allowed in a function or block"}},
		{"x: int, str = 1\n", []string{"1:4 error parse-error: invalid type annotation: a tuple of types needs parentheses"}},
		{"x = ...\n", []string{"1:5 error parse-error: got '.', want primary expression"}},
		{"y = cast(int, ...)\n", []string{"1:15 error parse-error: got '.', want primary expression"}},
		{"y = cast(list[...], [...])\n", []string{"1:22 error parse-error: got '.', want primary expression"}},
		{"def f[](): pass\n", []string{"1:7 error parse-error: got '[', want '('"}},
	} {
		if got := check(t, opts, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%q:\ngot  %q\nwant %q", tc.src, got, tc.want)
		}
	}
	buck2 := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzlBuck)
	if got := check(t, buck2, "x: () = 1\n"); len(got) != 0 {
		t.Errorf("buck2: got %q for an empty tuple", got)
	}
	// Buck2 has none of the rest.
	for _, src := range []string{"x: int\n", "type A = int\n", "def f[T](x: T): pass\n", "x: 1 = 1\n"} {
		if got := check(t, buck2, src); len(got) == 0 || !strings.Contains(got[0], " error ") {
			t.Errorf("buck2: %q: got %q, want an error", src, got)
		}
	}
}

// Buck2 2026-01-24 evaluates the accepted sources, and refuses the others.
func TestBuck2Ellipsis(t *testing.T) {
	const refused = "error parse-error: got '.', want primary expression"
	for _, tc := range []struct {
		kind filekind.Kind
		src  string
		want []string
	}{
		{filekind.KindBzlBuck, "T = tuple[str, ...]\n", nil},
		{filekind.KindBzlBuck, "T = ...\nU = [..., 1]\nV = str(...)\n", nil},
		{filekind.KindBzlBuck, "T = tuple[str, ...]\ndef f(x: tuple[str, ...] = (...,)) -> T:\n    return x\n", nil},
		// Buck2 has no cast, so the dots are a value here too.
		{filekind.KindBzlBuck, "y = cast(list[...], 1)\n", []string{"1:5 warning unknown-name: undefined: cast"}},
		{filekind.KindBzlBuck, "T = tuple[Unknown, ...]\n", []string{"1:11 warning unknown-name: undefined: Unknown"}},
		{filekind.KindBzlBuck, "T = tuple[str, ...\n", []string{"2:1 error parse-error: got end of file, want ']'"}},
		{filekind.KindBUCK, "T = tuple[str, ...]\n", []string{"1:16 " + refused}},
	} {
		if got := check(t, OptionsFor(predeclared.Provider{}, "buck2", tc.kind), tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%s %q:\ngot  %q\nwant %q", tc.kind, tc.src, got, tc.want)
		}
	}
	plain := OptionsFor(predeclared.Provider{}, "starlark", filekind.KindStarlark)
	if got := check(t, plain, "T = tuple[str, ...]\n"); !slices.Equal(got, []string{"1:16 " + refused}) {
		t.Errorf("plain Starlark: got %q", got)
	}
}

func TestNamesInRandomAnnotations(t *testing.T) {
	testNamesInRandomAnnotations(t, builtins.ResolvedTypes)
	testNamesInRandomAnnotations(t, builtins.IgnoredTypes)
}

func testNamesInRandomAnnotations(t *testing.T, types builtins.TypeSyntax) {
	t.Helper()
	opts := DefaultOptions().WithEnvironment(builtins.Environment{Names: []string{"typing", "record", "field", "cast"}, Types: types})
	for seed := range uint64(1000) {
		prog := annotationtest.New(seed, annotationtest.Options{Ellipsis: true, Comments: true, Bazel: types == builtins.IgnoredTypes})
		if types == builtins.IgnoredTypes {
			prog.Undefined = nil
		}
		diags, err := New(opts).CheckFile("f.bzl", []byte(prog.Source))
		if err != nil {
			t.Fatal(err)
		}
		var undefined, unused []string
		for _, d := range diags {
			_, name, _ := strings.Cut(d.Message, " ")
			switch d.Code {
			case "undefined":
				name, _, _ = strings.Cut(name, " ")
				undefined = append(undefined, name)
			case "unused":
				unused = append(unused, strings.Split(d.Message, `"`)[1])
			default:
				t.Fatalf("seed %d: %v\n%s", seed, d, prog.Source)
			}
		}
		slices.Sort(unused)
		if !slices.Equal(undefined, prog.Undefined) || !slices.Equal(unused, prog.UnusedLoads) {
			t.Fatalf("seed %d: undefined %q, want %q; unused %q, want %q\n%s", seed, undefined, prog.Undefined, unused, prog.UnusedLoads, prog.Source)
		}
	}
}
