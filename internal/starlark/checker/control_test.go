package checker

import (
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestTopLevelControlByDialect(t *testing.T) {
	const src = "X = {}\nfor i in [1, 2]:\n    if i == 1:\n        continue\n    X[str(i)] = i\nif X:\n    Y = 1\nelif 1:\n    Z = 2\nelse:\n    pass\n"
	const ifError = "error resolve-error: if statement not within a function"
	notAllowed := []string{"2:1 error resolve-error: for loop not within a function", "3:5 " + ifError, "6:1 " + ifError, "8:1 " + ifError}
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
		want    []string // the start of each finding
	}{
		{"buck2", filekind.KindBzl, nil},
		{"buck2", filekind.KindBzlBuck, nil},
		{"buck2", filekind.KindBUCK, notAllowed},
		{"bazel", filekind.KindBzl, notAllowed},
		{"bazel", filekind.KindBUILD, []string{"2:1 error rejected-syntax: for statements", "6:1 error rejected-syntax: if statements"}},
		{"starlark", filekind.KindStarlark, notAllowed},
	} {
		got := check(t, OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind), src)
		if !slices.EqualFunc(got, tc.want, strings.HasPrefix) {
			t.Errorf("%s %s: got %q, want %q", tc.dialect, tc.kind, got, tc.want)
		}
	}
}

// Buck2 refuses these at the top level of a .bzl file too.
func TestTopLevelControlErrors(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl)
	for src, want := range map[string]string{
		"if 1:\n    load(\"a\", \"b\")\n    b()\n":          "2:5 error resolve-error: load statement within a conditional",
		"for i in [1]:\n    load(\"a\", \"b\")\n    b(i)\n": "2:5 error resolve-error: load statement within a loop",
		"while 1:\n    pass\n":                              "1:1 error resolve-error: this Starlark dialect does not support while loops",
		"for i in [1]:\n    return\n":                       "2:5 error resolve-error: return statement not within a function",
		"if 1:\n    break\n":                                "2:5 error resolve-error: break not in a loop",
		"for i in [1]:\n    X = unheard(i)\n":               "2:9 warning unknown-name: undefined: unheard",
	} {
		if got := check(t, opts, src); len(got) != 1 || !strings.HasPrefix(got[0], want) {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
}
