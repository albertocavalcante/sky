package checker

import (
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestRebindingByDialect(t *testing.T) {
	for src, want := range map[string]string{
		"X = 1\nX = 2\n":                                            "2:1 error resolve-error: cannot reassign global X declared at f.bzl:1:1",
		"X = 1\nX += 2\n":                                           "2:1 error resolve-error: cannot reassign global X declared at f.bzl:1:1",
		"X = 1\n[X, Y] = [1, 2]\n":                                  "2:2 error resolve-error: cannot reassign global X declared at f.bzl:1:1",
		"load(\":a.bzl\", \"X\")\nY = X\nX = 1\n":                   "3:1 error resolve-error: cannot reassign local X declared at f.bzl:1:17",
		"X = 1\nload(\":a.bzl\", \"X\")\nY = X\n":                   "",
		"load(\":a.bzl\", \"X\", X = \"Y\")\nZ = X\n":               "1:21 error resolve-error: cannot reassign top-level X",
		"X = 1\nX = unheard(X)\n":                                   "2:1 error resolve-error: cannot reassign global X declared at f.bzl:1:1",
		"load(\":a.bzl\", \"X\")\nload(\":b.bzl\", \"X\")\nZ = X\n": "2:17 error resolve-error: cannot reassign top-level X",
	} {
		for _, kind := range []filekind.Kind{filekind.KindBUCK, filekind.KindBzl, filekind.KindBzlBuck} {
			got := check(t, OptionsFor(predeclared.Provider{}, "buck2", kind), src)
			got = slices.DeleteFunc(got, func(s string) bool {
				return s == "2:5 warning unknown-name: undefined: unheard" || strings.Contains(s, "never used") // see TestReplacedLoads
			})
			if len(got) != 0 {
				t.Errorf("buck2 %s: %q: got %q, want nothing", kind, src, got)
			}
		}
		// The other dialects keep the error.
		for _, d := range []string{"bazel", "starlark"} {
			kind := map[string]filekind.Kind{"bazel": filekind.KindBzl, "starlark": filekind.KindStarlark}[d]
			if got := check(t, OptionsFor(predeclared.Provider{}, d, kind), src); want != "" && !slices.Contains(got, want) {
				t.Errorf("%s: %q: got %q, want %q", d, src, got, want)
			}
		}
	}
}

// Buck2 collects the names of the whole file first, so a loop may use a name that a
// later line binds. A name that no line binds is still unknown.
func TestRebindingLooksAtTheWholeFile(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl)
	for src, want := range map[string][]string{
		"for i in [0, 1]:\n    if i:\n        print(X)\n    X = i\n    X = i + 1\n": nil,
		"if read_config(\"a\", \"b\"):\n    X = 1\nelse:\n    X = 2\n":              nil,
		"for i in [1]:\n    pass\nfor i in [2]:\n    pass\n":                        nil,
		"def f():\n    return 1\ndef f():\n    return Y\nf()\n":                     {"4:12 warning unknown-name: undefined: Y"},
		"def f():\n    x = 1\n    x = 2\n    return x\n":                            nil,
	} {
		if got := check(t, opts, src); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
}

// A load whose name is bound again and never read is unused, as in a BUILD file.
func TestUnusedLoadWithBuck2Rebinding(t *testing.T) {
	for _, src := range []string{
		"load(\":a.bzl\", \"X\")\nX = 1\n",
		"load(\":a.bzl\", \"X\")\nload(\":b.bzl\", \"X\")\n",
	} {
		opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBUCK)
		opts.ReportUnused = true
		got := check(t, opts, src)
		if !slices.Contains(got, `1:17 warning unused: loaded symbol "X" is never used`) {
			t.Errorf("%q: got %q", src, got)
		}
	}
	// Elsewhere the second load is the error, and the first gets no other finding.
	opts := OptionsFor(predeclared.Provider{}, "starlark", filekind.KindStarlark)
	opts.ReportUnused = true
	got := check(t, opts, "load(\":a.bzl\", \"X\")\nload(\":b.bzl\", \"X\")\n")
	if want := []string{"2:17 error resolve-error: cannot reassign top-level X"}; !slices.Equal(got, want) {
		t.Errorf("starlark: got %q, want %q", got, want)
	}
}

// A load that a later statement replaces before anything reads it is unused.
func TestReplacedLoads(t *testing.T) {
	const load = "load(\":a.bzl\", \"X\")\n"
	first := []string{`1:17 warning unused: loaded symbol "X" is never used`}
	for src, want := range map[string][]string{
		load + "X = 1\nprint(X)\n":                       first,
		load + "(X, Y) = (1, 2)\nprint(X)\n":             first,
		load + "def X():\n    return 1\nX()\n":           first,
		load + "X = 1\ndef f():\n    return X\nf()\n":    first,
		load + "X = 1\nX += X\n":                         first,
		load + "X = 1\nprint(X)\nX = 2\n":                first,
		load + load + "print(X)\n":                       first,
		load + load + "X = 1\nprint(X)\n":                {first[0], `2:17 warning unused: loaded symbol "X" is never used`},
		"load(\":a.bzl\", \"X\", X = \"Y\")\nprint(X)\n": first,
		"X = 1\n" + load + "X = 2\nprint(X)\n":           {`2:17 warning unused: loaded symbol "X" is never used`},

		// Something may read it first.
		load + "print(X)\nX = 1\nprint(X)\n":               nil,
		load + "X = X + 1\nprint(X)\n":                     nil,
		load + "X += 1\nprint(X)\n":                        nil,
		load + "X[0] = 1\nX = 1\n":                         nil,
		load + "def f():\n    return X\nf()\nX = 1\n":      nil,
		load + "def f(a: X):\n    return a\nX = 1\nf(X)\n": nil,
		load + "def X(a = X):\n    return a\nX()\n":        nil,
		"def f():\n    return X\n" + load + "f()\nX = 1\n": nil,

		// Nothing may have replaced it.
		load + "if len([]):\n    X = 1\nprint(X)\n":                 nil,
		load + "for X in []:\n    pass\nprint(X)\n":                 nil,
		load + "def f():\n    X = 1\n    return X\nf()\nprint(X)\n": nil,
		load + "Y = struct()\nY.X = 1\nprint(X)\n":                  nil,
		load + "Y = [X for X in [1]]\nprint(X, Y)\n":                nil,
		load + "print(X)\n":                                         nil,
	} {
		for _, kind := range []filekind.Kind{filekind.KindBzl, filekind.KindBzlBuck} {
			opts := OptionsFor(predeclared.Provider{}, "buck2", kind)
			opts.ReportUnused = true
			if got := check(t, opts, src); !slices.Equal(got, want) {
				t.Errorf("%s: %q: got %q, want %q", kind, src, got, want)
			}
		}
		// Bazel's .bzl files refuse the second binding, so nothing changes there.
		opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)
		opts.ReportUnused = true
		for _, got := range check(t, opts, src) {
			if strings.Contains(got, "never used") && !strings.HasPrefix(got, "1:17") {
				t.Errorf("bazel: %q: got %q", src, got)
			}
		}
	}
}
