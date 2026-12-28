package checker

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

func TestEscapesByDialect(t *testing.T) {
	const (
		unknown = `1:5 error parse-error: invalid escape sequence \d`
		hex     = `1:5 error parse-error: non-ASCII hex escape \x85 (use \u0085 for the UTF-8 encoding of U+0085)`
		oct200  = `1:5 error parse-error: non-ASCII octal escape \200 (use \u0080 for the UTF-8 encoding of U+0080)`
		oct377  = `1:5 error parse-error: non-ASCII octal escape \377 (use \u00FF for the UTF-8 encoding of U+00FF)`
	)
	for _, tc := range []struct {
		dialect string
		kind    filekind.Kind
		escapes builtins.EscapeSyntax
	}{
		{"buck2", filekind.KindBzl, builtins.Buck2Escapes},
		{"buck2", filekind.KindBzlBuck, builtins.Buck2Escapes},
		{"buck2", filekind.KindBUCK, builtins.Buck2Escapes},
		{"bazel", filekind.KindBzl, builtins.BazelEscapes},
		{"bazel", filekind.KindBUILD, builtins.BazelEscapes},
		{"bazel", filekind.KindMODULE, builtins.BazelEscapes},
		{"bazel", filekind.KindWORKSPACE, builtins.BazelEscapes},
		{"bazel", filekind.KindREPO, builtins.BazelEscapes},
		{"bazel", filekind.KindVENDOR, builtins.BazelEscapes},
		{"bazel", filekind.KindScl, builtins.StandardEscapes},
		{"starlark", filekind.KindStarlark, builtins.StandardEscapes},
		{"unknown", filekind.KindStarlark, builtins.StandardEscapes},
	} {
		opts := OptionsFor(predeclared.Provider{}, tc.dialect, tc.kind)
		for _, c := range []struct {
			src         string
			minAccepted builtins.EscapeSyntax
			strict      string // exact message under StandardEscapes; "" means any single error
		}{
			{`X = "\a\x41\101\u00e9\\"`, builtins.StandardEscapes, "ok"},
			{`X = "\200"`, builtins.BazelEscapes, oct200},
			{`X = "\377"`, builtins.BazelEscapes, oct377},
			{`X = "\2008"`, builtins.BazelEscapes, oct200},
			{`X = "\d"`, builtins.Buck2Escapes, unknown},
			{`X = "\x85"`, builtins.Buck2Escapes, hex},
			{`X = "\400"`, builtins.Buck2Escapes + 1, ""},
			{`X = "\ud800"`, builtins.Buck2Escapes + 1, ""},
			{`X = "\x8"`, builtins.Buck2Escapes + 1, ""},
			{`X = "\d" + "\400"`, builtins.Buck2Escapes + 1, unknown},
			{`X = "\200" + "\400"`, builtins.Buck2Escapes + 1, oct200},
		} {
			got := check(t, opts, c.src+"\n")
			switch {
			case tc.escapes >= c.minAccepted:
				if len(got) != 0 {
					t.Errorf("%s %s: %s: got %q, want nothing", tc.dialect, tc.kind, c.src, got)
				}
			case tc.escapes == builtins.StandardEscapes && c.strict != "":
				if !slices.Equal(got, []string{c.strict}) {
					t.Errorf("%s %s: %s: got %q, want %q", tc.dialect, tc.kind, c.src, got, c.strict)
				}
			case len(got) != 1:
				t.Errorf("%s %s: %s: got %q, want an error", tc.dialect, tc.kind, c.src, got)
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
		{"X = f\"\\d\"\nY = fr'\\d'\n", nil},
		{"Y = = 1\nX = \"\\d\"\n", []string{"1:5 error parse-error: got '=', want primary expression"}},
	} {
		if got := check(t, opts, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%q:\ngot  %q\nwant %q", tc.src, got, tc.want)
		}
	}
	// A name in a load statement does not become valid.
	if got := check(t, opts, "load(\"a.bzl\", \"\\d\")\n"); len(got) != 1 {
		t.Errorf("load: got %q, want one error", got)
	}
}

// Bazel files accept \200-\377 (as used in aspect_bazel_lib's byte table and
// rules_python's _BYTES table) while preserving positions and rejecting escapes
// that Bazel itself rejects.
func TestBazelOctalEscapes(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "bazel", filekind.KindBzl)

	// aspect_bazel_lib@2.22.5/lib/private/strings.bzl maps "\000".."\377" to 0..255.
	var table strings.Builder
	table.WriteString("_ORD = {\n")
	for i := range 256 {
		fmt.Fprintf(&table, "    \"\\%03o\": %d,\n", i, i)
	}
	table.WriteString("}\n")
	if got := check(t, opts, table.String()); len(got) != 0 {
		t.Errorf("aspect_bazel_lib byte map: got %q, want nothing", got)
	}

	// rules_python@2.6.0-rc0/python/private/pypi/sdist_requirement.bzl lists every
	// byte \000..\377 in one concatenated string (including all 0x0e..0x1f marks).
	var concat strings.Builder
	concat.WriteString("_BYTES = (\n")
	for row := range 16 {
		concat.WriteString(`    "`)
		for col := range 16 {
			fmt.Fprintf(&concat, "\\%03o", row*16+col)
		}
		if row < 15 {
			concat.WriteString("\" +\n")
		} else {
			concat.WriteString("\"\n")
		}
	}
	concat.WriteString(")\n")
	if got := check(t, opts, concat.String()); len(got) != 0 {
		t.Errorf("rules_python _BYTES table: got %q, want nothing", got)
	}

	for _, tc := range []struct {
		src  string
		want []string
	}{
		{"X = \"é\\200\\377\"; Y = nope\n", []string{"1:22 warning unknown-name: undefined: nope (did you mean None?)"}},
		{"X = \"\\200\" + \"\\400\"\n", []string{`1:14 error parse-error: non-ASCII octal escape \400 (use \u0100 for the UTF-8 encoding of U+0100)`}},
		{"X = \"\\200\" + \"\\d\"\n", []string{`1:14 error parse-error: invalid escape sequence \d`}},
		{"X = \"\\200\" + \"\\x80\"\n", []string{`1:14 error parse-error: non-ASCII hex escape \x80 (use \u0080 for the UTF-8 encoding of U+0080)`}},
		{"X = \"\\200\"\nY = = 1\n", []string{"2:5 error parse-error: got '=', want primary expression"}},
		{"load(\"a.bzl\", \"b\\200\")\n", []string{`1:16 warning unused: loaded symbol "b\200" is never used`}},
	} {
		if got := check(t, opts, tc.src); !slices.Equal(got, tc.want) {
			t.Errorf("%q:\ngot  %q\nwant %q", tc.src, got, tc.want)
		}
	}
}
