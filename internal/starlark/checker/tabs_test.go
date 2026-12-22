package checker

import (
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Buck2 refuses a file with a tab anywhere, and names no place. skycheck reports
// the first one.
func TestTabsByDialect(t *testing.T) {
	const message = " error rejected-syntax: tabs are not allowed in "
	for src, pos := range map[string]string{
		"def f():\n\treturn 1\n":           "2:1",
		"X = [\n    1,\n\t2,\n]\n":         "3:1",
		"X = 1\t+ 2\n":                     "1:6",
		"X = \"é\ta\tb\"\n":                "1:7",
		"X = 1  # a\tb\n":                  "1:11",
		"X = \"\"\"a\n\tb\"\"\"\n\tY = \n": "2:1",
		"\ufeffX = 1\t\n":                  "1:7",
		"X = 1\rY = \t2\r\nZ = 3\t\n":      "2:5", // a lone "\r" ends a line for the parser
	} {
		for kind, files := range map[filekind.Kind]string{
			filekind.KindBUCK:    "build files of the buck2 dialect",
			filekind.KindBzl:     "the buck2 dialect",
			filekind.KindBzlBuck: "the buck2 dialect",
		} {
			var got []string
			for _, d := range check(t, OptionsFor(predeclared.Provider{}, "buck2", kind), src) {
				if strings.Contains(d, "tabs") {
					got = append(got, d)
				}
			}
			if want := []string{pos + message + files + ", not even in strings and comments"}; !slices.Equal(got, want) {
				t.Errorf("buck2 %s: %q: got %q, want %q", kind, src, got, want)
			}
		}
		for d, kind := range map[string]filekind.Kind{"bazel": filekind.KindBzl, "starlark": filekind.KindStarlark} {
			for _, got := range check(t, OptionsFor(predeclared.Provider{}, d, kind), src) {
				if strings.Contains(got, "tabs") {
					t.Errorf("%s: %q: got %q", d, src, got)
				}
			}
		}
	}
	want := []string{
		"1:5 error undefined: undefined: a",
		"2:6" + message + "build files of the buck2 dialect, not even in strings and comments",
		"3:5 error undefined: undefined: b",
	}
	if got := check(t, OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBUCK), "X = a\nY = 1\t\nZ = b\n"); !slices.Equal(got, want) {
		t.Errorf("order: got %q, want %q", got, want)
	}
	if got := check(t, OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl), "X = \"\\t\"\n"); len(got) != 0 {
		t.Errorf("escape: got %q, want nothing", got)
	}
}

// The parser sees a changed file when only Buck2 accepts an escape. The messages
// must show the name as the file has it.
func TestMessagesShowEscapesAsWritten(t *testing.T) {
	opts := OptionsFor(predeclared.Provider{}, "buck2", filekind.KindBzl)
	opts.ReportUnused = true
	for src, want := range map[string]string{
		"load(\"a\", \"b\\d\")\n":                  `1:12 warning unused: loaded symbol "b\d" is never used`,
		"load(\"a\", \"b\\x85\")\n":                `1:12 warning unused: loaded symbol "b\x85" is never used`,
		"X = \"\\d\"\nload(\"a\", \"b?d\")\n":      `2:12 warning unused: loaded symbol "b?d" is never used`,
		"X = f\"{1}\\d\"\nload(\"a\", \"b\\d\")\n": `2:12 warning unused: loaded symbol "b\d" is never used`,
		// Control characters of the file are no marks of Mask.
		"load(\"a\", \"b\\d\\x5cx0e\")\n":        `1:12 warning unused: loaded symbol "b\d\\x0e" is never used`,
		"X = \"\\d\"\nload(\"a\", \"b\\x1a\")\n": `2:12 warning unused: loaded symbol "b\x1a" is never used`,
		"load(\"a\", \"b\\d\\x0e\")\n":           `1:12 warning unused: loaded symbol "b\d\x0e" is never used`,
		"load(\"a\", \"b\\d\x0e\\17\\u0010\")\n": `1:12 warning unused: loaded symbol "b\d\x0e\x0f\x10" is never used`,
	} {
		if got := check(t, opts, src); !slices.Equal(got, []string{want}) {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
}
