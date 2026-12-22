package checker

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestBuck2BuildFileSyntax(t *testing.T) {
	const (
		noDef  = "error rejected-syntax: functions may not be defined with def in build files"
		noStar = "error rejected-syntax: keyword-only parameters after a bare * are not allowed in build files"
	)
	for src, want := range map[string][]string{
		"def f():\n    return 1\nf()\n":                      {"1:1 " + noDef},
		"def f(*, a):\n    return a\nf(a = 1)\n":             {"1:1 " + noDef},
		"def f(*args):\n    return [args, lambda *, a: a]\n": {"1:1 " + noDef},
		"X = lambda *, a: a\n":                               {"1:12 " + noStar},
		"X = lambda b, *, a = 1, **k: a\n":                   {"1:15 " + noStar},
		"X = [lambda: lambda *, a: a]\n":                     {"1:21 " + noStar},
		"X = lambda a, b = 1, *args, c, **k: [a, c]\n":       nil,
		"X = 2 * 3\nY = glob(*[[\"a\"]])\n":                  nil,
		// Buck2 loads anywhere at the top level, unlike Bazel. The resolver has
		// nothing to add about a load in a def that is refused already.
		"X = 1\nload(\":a.bzl\", \"a\")\nY = a\n":          nil,
		"def f():\n    load(\":a.bzl\", \"a\")\n    a()\n": {"1:1 " + noDef},
		"X = [f for f in [1]]\nY = b\"a\"\n":               nil,
	} {
		if got := check(t, OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBUCK), src); !slices.Equal(got, want) {
			t.Errorf("BUCK: %q: got %q, want %q", src, got, want)
		}
	}
}

// Other Buck2 files, Bazel .bzl files and plain Starlark have both constructs.
func TestFunctionsOutsideBuck2BuildFiles(t *testing.T) {
	const src = "def f(*, a):\n    return a\nX = lambda *, a: f(a = a)\n"
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
	}{
		{"buck2", filekind.KindBzl},
		{"buck2", filekind.KindBzlBuck},
		{"bazel", filekind.KindBzl},
		{"starlark", filekind.KindStarlark},
	} {
		if got := check(t, OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind), src); len(got) != 0 {
			t.Errorf("%s %s: got %q, want nothing", tc.dialect, tc.kind, got)
		}
	}
}
