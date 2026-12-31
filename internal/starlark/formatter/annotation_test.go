package formatter_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/annotation/annotationtest"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// readAnnotated returns the types and the rest of a program.
func readAnnotated(t *testing.T, src string) (types []string, rest string) {
	t.Helper()
	f, err := annotation.Parse(&syntax.FileOptions{}, "f.bzl", []byte(src), 0, annotation.Buck2)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	for _, typ := range f.Types {
		types = append(types, annotationtest.Dump(typ))
	}
	return types, annotationtest.Dump(f.File, f.Types...)
}

func TestFormatKeepsAnnotations(t *testing.T) {
	for _, engine := range formatter.Engines() {
		for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBzlBuck} {
			refused := 0
			for seed := range uint64(400) {
				comments := seed%2 == 0
				src := annotationtest.New(seed, annotationtest.Options{Comments: comments}).Source
				out, err := engine.Format([]byte(src), "f.bzl", kind)
				if comments && errors.Is(err, formatter.ErrInvalidFormattedOutput) {
					// The buildtools printer has no place for some comments inside of
					// an expression. A refusal leaves the file alone.
					refused++
					continue
				}
				if err != nil {
					t.Fatalf("%s, seed %d: %v\n%s", engine.Name(), seed, err, src)
				}
				types, rest := readAnnotated(t, src)
				gotTypes, gotRest := readAnnotated(t, string(out))
				if !slices.Equal(gotTypes, types) || gotRest != rest {
					t.Fatalf("%s, seed %d: the program changed:\n%s\n=>\n%s", engine.Name(), seed, src, out)
				}
				again, err := engine.Format(out, "f.bzl", kind)
				if err != nil || string(again) != string(out) {
					t.Fatalf("%s, seed %d: a second run changes the result (%v):\n%s\n=>\n%s", engine.Name(), seed, err, out, again)
				}
			}
			if refused > 100 {
				t.Errorf("%s: refused %d of 200 programs with comments", engine.Name(), refused)
			}
		}
	}
}

// The check of the operand of not reads types that go.starlark.net does not know.
func TestFormatAnnotationsAndNot(t *testing.T) {
	const src = "def f( x : list[ str ]|None )->typing.Any :\n    y : str|None=not x\n    return y\n"
	const want = "def f(x: list[str] | None) -> typing.Any:\n    y: str | None = not x\n    return y\n"
	out, err := formatter.Buildtools.Format([]byte(src), "f.bzl", filekind.KindBzl)
	if err != nil || string(out) != want {
		t.Errorf("got %v\n%s", err, out)
	}
}

// Type syntax of Bazel that is not in Buck2.
func TestFormatBazelTypeSyntax(t *testing.T) {
	const src = "x:tuple[ str,... ]=f()\ntype  A=int\ntype B[ T ]=list[T]\n\ndef f[ T ](x:T):\n    y:int\n    y=1\n    return y\n"
	const want = "x: tuple[str, ...] = f()\ntype A = int\ntype B[T] = list[T]\n\ndef f[T](x: T):\n    y: int\n    y = 1\n    return y\n"
	out, err := formatter.Buildtools.Format([]byte(src), "f.bzl", filekind.KindBzl)
	if err != nil || string(out) != want {
		t.Errorf("got %v\n%s", err, out)
	}
}

// Type syntax that buildtools cannot read.
func TestFormatRefusesUnknownTypeSyntax(t *testing.T) {
	for src, want := range map[string]string{
		"type A = f(1)\n":      "f.bzl:1:12: syntax error near (",
		"x: list[...] = 1 1\n": "f.bzl:1:19: syntax error near 1",
	} {
		_, err := formatter.Buildtools.Format([]byte(src), "f.bzl", filekind.KindBzl)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
}

// Bazel accepts any expression as a type, but it must be one of Starlark. The
// buildtools parser also reads numbers such as 01, which the printer would turn
// into 0o1, so that a file that no Starlark can read would become a valid one.
func TestFormatRefusesTypesThatAreNotStarlark(t *testing.T) {
	for _, src := range []string{
		"def A(A0:01):00",
		"def f() -> 01:\n    pass\n",
		"x: 01 = 1\n",
		"x: (01) = 1\n",
		"x: list[01] = []\n",
		"x: [str, 01] = 1\n",
		"x: {01} = 1\n",
		"x: 08 = 1\n",
		"x: 0x = 1\n",
		"x: 1__0 = 1\n",
		"x: 1a\n",
	} {
		for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBzlBuck, filekind.KindStarlark} {
			out, err := formatter.Buildtools.Format([]byte(src), "f.bzl", kind)
			if err == nil || out != nil {
				t.Errorf("%v: Format(%q) = %q, %v; want a syntax error", kind, src, out, err)
			}
		}
	}
}

// Strings can have escapes that go.starlark.net does not know.
func TestFormatTypesWithStrings(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		// Bazel accepts this escape, and Buck2 the next ones.
		{`x: [..., None] = 1`, `x: [..., None] = 1`},
		{`x: ["\"", None] = 1`, `x: ["\"", None] = 1`},
		{`x: "\303\251" = 1`, `x: "\303\251" = 1`},
		{`x: "\x80" = 1`, `x: "\x80" = 1`},
		{`x: "a\d" = 1`, `x: "a\\d" = 1`},
		{`x: 'a\d' = 1`, `x: "a\\d" = 1`},
		{`x: r"a\d" = 1`, `x: r"a\d" = 1`},
		{"x: \"\"\"a\\d\nb\"\"\" = 1", "x: \"\"\"a\\\\d\nb\"\"\" = 1"},
		{"x: [\n    \"a\\d\",\n    None,\n] = 1", "x: [\n    \"a\\\\d\",\n    None,\n] = 1"},
		{`x: ["\d", None] = 1`, `x: ["\\d", None] = 1`},
	} {
		for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBzlBuck, filekind.KindStarlark} {
			out, err := formatter.Buildtools.Format([]byte(tc.src+"\n"), "f.bzl", kind)
			if err != nil || string(out) != tc.want+"\n" {
				t.Errorf("%v: Format(%q) = %q, %v; want %q", kind, tc.src, out, err, tc.want+"\n")
			}
		}
	}
}

// Bazel accepts any expression as a type.
func TestFormatExpressionsAsTypes(t *testing.T) {
	const src = "def f(x:\"a:b\",y:g( 1 )=2)->[a  for a in b]:\n    z:not  a=cast( list[int],x )\n    return z\n"
	const want = "def f(x: \"a:b\", y: g(1) = 2) -> [a for a in b]:\n    z: not a = cast(list[int], x)\n    return z\n"
	out, err := formatter.Buildtools.Format([]byte(src), "f.bzl", filekind.KindBzl)
	if err != nil || string(out) != want {
		t.Errorf("got %v\n%s", err, out)
	}
}

// A comma after the last *args or **kwargs is valid in a call and in a def, but not
// in a lambda. The spec has it in "DefStmt" and "CallSuffix" only.
func TestCommaAfterLastStar(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"f(\n    a,\n    *b\n)\n", "f(\n    a,\n    *b,\n)\n"},
		{"f(\n    a,\n    **b\n)\n", "f(\n    a,\n    **b,\n)\n"},
		{"def f(\n        a,\n        *b\n):\n    pass\n", "def f(\n        a,\n        *b,\n):\n    pass\n"},
		{"def f(\n        a,\n        **b\n):\n    pass\n", "def f(\n        a,\n        **b,\n):\n    pass\n"},
		{"x = (lambda a,\n            *b: a)\n", ""},
		{"x = (lambda a,\n            **b: a)\n", ""},
		{"x = (lambda\n     **b\n     : b)\n", ""},
	} {
		for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBzlBuck, filekind.KindStarlark} {
			out, err := formatter.Format([]byte(tc.src), "f.star", kind)
			if err != nil {
				t.Errorf("%v: Format(%q): %v", kind, tc.src, err)
				continue
			}
			if tc.want != "" && string(out) != tc.want {
				t.Errorf("%v: Format(%q) = %q, want %q", kind, tc.src, out, tc.want)
			}
			if _, err := (&syntax.FileOptions{}).Parse("f.star", out, 0); err != nil {
				t.Errorf("%v: starlark-go refuses %q: %v", kind, out, err)
			}
		}
	}
}

// buildtools before 10.3.0 could not read any of these files.
func TestFormatNewTypeSyntax(t *testing.T) {
	for src, want := range map[string]string{
		"type A=int\n":                        "type A = int\n",
		"type P[T]=tuple[T,T]\n":              "type P[T] = tuple[T, T]\n",
		"W:list[str]\n":                       "W: list[str]\n",
		"def f[T](x:T)->T: pass\n":            "def f[T](x: T) -> T:\n    pass\n",
		"def f(x:Callable[...,None]): pass\n": "def f(x: Callable[..., None]):\n    pass\n",
	} {
		out, err := formatter.Format([]byte(src), "f.bzl", filekind.KindBzl)
		if err != nil || string(out) != want {
			t.Errorf("Format(%q) = %q, %v; want %q", src, out, err, want)
		}
	}
}
