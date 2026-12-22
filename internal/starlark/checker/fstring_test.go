package checker

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestFStringsByDialect(t *testing.T) {
	const extension = "; they are an extension, not in the Starlark spec"
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
		files   string // that have none
	}{
		{"buck2", filekind.KindBzl, ""},
		{"buck2", filekind.KindBzlBuck, ""},
		{"buck2", filekind.KindBUCK, ""},
		{"bazel", filekind.KindBzl, ".bzl files of the bazel dialect"},
		{"bazel", filekind.KindScl, ".scl files of the bazel dialect"},
		{"bazel", filekind.KindBUILD, "BUILD files of the bazel dialect"},
		{"bazel", filekind.KindMODULE, "MODULE.bazel files of the bazel dialect"},
		{"starlark", filekind.KindStarlark, "the starlark dialect"},
	} {
		opts := OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind)
		for src, pos := range map[string]string{
			"X = 1\nY = f\"a\"\n":                  "2:5",
			"X = 1\nY = fr'\\d{X}'\n":              "2:5",
			"X = 1\nY = str(f\"\"\"{X}\n\"\"\")\n": "2:9",
		} {
			var want []string
			if tc.files != "" {
				want = []string{pos + " error parse-error: f-strings are not allowed in " + tc.files + extension}
			}
			if got := check(t, opts, src); !slices.Equal(got, want) {
				t.Errorf("%s %s: %q:\ngot  %q\nwant %q", tc.dialect, tc.kind, src, got, want)
			}
		}
		// Another error is not about an f-string.
		if got := check(t, opts, "Y = = 1\nX = f\"a\"\n"); !slices.Equal(got, []string{"1:5 error parse-error: got '=', want primary expression"}) {
			t.Errorf("%s %s: got %q", tc.dialect, tc.kind, got)
		}
	}
}

func TestNamesInFStrings(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl)
	opts.ReportUnused = true
	for src, want := range map[string][]string{
		"load(\":a.bzl\", \"x\")\ndef g(y):\n    z = 1\n    return f\"é {x} {y!r} {z + 1}\"\n": nil,
		"load(\":a.bzl\", \"x\")\nY = f\"{{x}}\"\n":                                            {"1:17 warning unused: loaded symbol \"x\" is never used"},
		"def g():\n    z = 1\n    return f\"z\"\n":                                             {"2:5 warning unused: local variable \"z\" is assigned but never used"},
		"Y = f\"é {nope}\"\n":                                                                  {"1:10 warning unknown-name: undefined: nope (did you mean None?)"},
		"Y = f\"{f\"{nope}\"}\"; f = 1\n":                                                      {"1:11 warning unknown-name: undefined: nope (did you mean None?)"},
		"Y = f\"\\d\\x85{[q for q in [1]]}\"\nZ = \"\\d\"\n":                                   nil,
		"def g(x: int) -> str:\n    y: int = x\n    return f\"{y}\"\n":                         nil,
		"def g(x: f\"a\"):\n    return x\n":                                                    {"1:10 error invalid-type: an f-string is not allowed in a type annotation"},
		"Y = f\"{x\"\n":                                                                        {"1:7 error parse-error: the '{' of the f-string has no '}'"},
		"Y = f\"{Y Y}\"\n":                                                                     {"1:11 error parse-error: got identifier in an f-string"},
		"\ufeffY = f\"{}\"\n":                                                                  {"1:8 error parse-error: no expression between '{' and '}' of the f-string"},
		"f\"{str}\" = 1\n":                                                                     {"1:1 error parse-error: can't assign to an f-string"},
		"f = 1\nY = f([f\"{f}\"])\n":                                                           nil,
	} {
		if got := check(t, opts, src); !slices.Equal(got, want) {
			t.Errorf("%q:\ngot  %q\nwant %q", src, got, want)
		}
	}
}
