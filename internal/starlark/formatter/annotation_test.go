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

// Type syntax that buildtools cannot read.
func TestFormatRefusesUnknownTypeSyntax(t *testing.T) {
	for src, want := range map[string]string{
		"x: tuple[str, ...] = f()\n":  "f.bzl:1:17: syntax error near .",
		"type A = int\n":              "f.bzl:1:7: syntax error near A",
		"def f[T](x: T):\n    pass\n": "f.bzl:1:7: syntax error near [",
		"x: int\ny = 1\n":             "f.bzl:2:1: syntax error near ",
	} {
		_, err := formatter.Buildtools.Format([]byte(src), "f.bzl", filekind.KindBzl)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %s", src, err, want)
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
