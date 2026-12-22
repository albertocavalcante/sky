package checker

import (
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestEscapesByDialect(t *testing.T) {
	const (
		unknown = `1:5 error parse-error: invalid escape sequence \d`
		hex     = `1:5 error parse-error: non-ASCII hex escape \x85 (use \u0085 for the UTF-8 encoding of U+0085)`
		octal   = `1:5 error parse-error: non-ASCII octal escape \377 (use \u00FF for the UTF-8 encoding of U+00FF)`
	)
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
		loose   bool
	}{
		{"buck2", filekind.KindBzl, true},
		{"buck2", filekind.KindBzlBuck, true},
		{"buck2", filekind.KindBUCK, true},
		{"bazel", filekind.KindBzl, false},
		{"bazel", filekind.KindScl, false},
		{"bazel", filekind.KindBUILD, false},
		{"bazel", filekind.KindMODULE, false},
		{"starlark", filekind.KindStarlark, false},
		{"unknown", filekind.KindStarlark, false},
	} {
		opts := OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind)
		for src, strict := range map[string]string{
			`X = "\d"`:                 unknown,
			`X = "\x85"`:               hex,
			`X = "\377"`:               octal,
			`X = "\400"`:               "", // an error everywhere
			`X = "\ud800"`:             "",
			`X = "\x8"`:                "",
			`X = "\d" + "\400"`:        unknown,
			`X = "\a\x41\101\u00e9\\"`: "ok",
		} {
			got := check(t, opts, src+"\n")
			switch {
			case strict == "ok" || tc.loose && strict != "" && src != `X = "\d" + "\400"`:
				if len(got) != 0 {
					t.Errorf("%s %s: %s: got %q, want nothing", tc.dialect, tc.kind, src, got)
				}
			case tc.loose || strict == "":
				if len(got) != 1 {
					t.Errorf("%s %s: %s: got %q, want an error", tc.dialect, tc.kind, src, got)
				}
			case !slices.Equal(got, []string{strict}):
				t.Errorf("%s %s: %s: got %q, want %q", tc.dialect, tc.kind, src, got, strict)
			}
		}
	}
}

// The rest of the file is checked, at its own positions.
func TestRestOfFileWithEscapes(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl)
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{"X = \"é\\d\\x85\"; Y = nope\n", []string{"1:20 warning unknown-name: undefined: nope (did you mean None?)"}},
		{"def f(x: strr = \"\\d\"):\n    return x\n", []string{"1:10 warning unknown-name: undefined: strr (did you mean str?)"}},
		{"X = \"\\d\" + \"\\400\"\n", []string{`1:12 error parse-error: non-ASCII octal escape \400 (use \u0100 for the UTF-8 encoding of U+0100)`}},
		{"X = \"\\d\"\nY = = 1\n", []string{"2:5 error parse-error: got '=', want primary expression"}},
		// An f-string is the error, not the escape in it.
		{"X = f\"\\d\"\n", []string{"1:10 error parse-error: got string literal, want newline"}},
		{"X = fr'\\d'\n", []string{"1:11 error parse-error: got string literal, want newline"}},
		{"Y = = 1\nX = \"\\d\"\n", []string{"1:5 error parse-error: got '=', want primary expression"}},
	} {
		if got := check(t, opts, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%q:\ngot  %q\nwant %q", tc.src, got, tc.want)
		}
	}
	// A name in a load statement does not become valid.
	if got := check(t, opts, "load(\"a\", \"\\d\")\n"); len(got) != 1 {
		t.Errorf("load: got %q, want one error", got)
	}
}
