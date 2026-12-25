package formatter_test

import (
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// bracketKinds are the kinds of file that have no formatter of their own in the CST engine.
var bracketKinds = []filekind.Kind{
	filekind.KindStarlark, filekind.KindSkyI, filekind.KindUnknown, filekind.KindScl, filekind.KindREPO, filekind.KindVENDOR,
}

// In brackets, both engines remove blank lines and add the last comma.
func TestBlankLinesAndCommasInBrackets(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"blank line", "f(\n    a = 1,\n\n    b = 2,\n)\n", "f(\n    a = 1,\n    b = 2,\n)\n"},
		{"blank line above a comment", "f(\n    a = 1,\n\n    # about b\n    b = 2,\n)\n", ""},
		{"comma", "f(\n    a,\n    **b\n)\n", "f(\n    a,\n    **b,\n)\n"},
		{"comma of a parameter", "def f(\n        a,\n        *b\n):\n    pass\n", "def f(\n        a,\n        *b,\n):\n    pass\n"},
		{"line breaks of Windows", "x = [\r\n    1,\r\n\r\n    2\r\n]\r\n", "x = [\n    1,\n    2,\n]\n"},
		{"value in parentheses", "x = (\n    1\n)\n", ""},
		{"type", "def f() -> dict[\n    str,\n    int\n]:\n    pass\n", ""},
		{"string", "f(\n    \"\"\"a\n\n    b\"\"\",\n)\n", ""},
	} {
		if tc.want == "" {
			tc.want = tc.src
		}
		for _, kind := range bracketKinds {
			for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
				got, err := checkIdempotent(t, engine, []byte(tc.src), kind)
				if err != nil || string(got) != tc.want {
					t.Errorf("%s, %s, %s: got\n%s(%v)\nwant\n%s", tc.name, kind, engine.Name(), got, err, tc.want)
				}
			}
		}
	}
}

// The comma behind the last argument comes in every kind of file.
func TestLastCommaInCalls(t *testing.T) {
	const src, want = "f(\n    *a,\n    **b\n)\n", "f(\n    *a,\n    **b,\n)\n"
	for _, k := range propertyKinds {
		for _, engine := range engineList() {
			if got, err := checkIdempotent(t, engine, []byte(src), k.kind); err != nil || string(got) != want {
				t.Errorf("%s, %s: got\n%s(%v)", k.kind, engine.Name(), got, err)
			}
		}
	}
}

// Loads can run where they stand in these files, and the order of a list can matter.
func TestCSTMovesNothingInPlainFiles(t *testing.T) {
	const src = "f()\n\nload(\"z\", \"z\", \"b\")\nload(\"a\", \"a\")\nload(\"a\", \"c\")\n\nr(\n    srcs = [\"b\", \"a\", \"b\"],\n    name = \"\\d\",\n)\nx = [\n    # keep sorted\n    \"b\",\n    \"a\",\n]\n"
	for _, kind := range []filekind.Kind{filekind.KindStarlark, filekind.KindSkyI, filekind.KindUnknown} {
		if got, err := checkIdempotent(t, formatter.CST, []byte(src), kind); err != nil || string(got) != src {
			t.Errorf("%s: got\n%s(%v)", kind, got, err)
		}
	}
}

// A file that the default engine cannot format itself keeps its layout.
func TestLightFormattingKeepsBrackets(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"tabs", "f(\n\ta,\n\n\tb\n)\ndef g():\n\tpass\n"},
		{"bytes", "f(\n    b'a',\n\n    b\n)\n"},
	} {
		got := formatDefault(tc.src, filekind.KindStarlark)
		if got.Err != nil || string(got.Formatted) != tc.src || got.Note == "" {
			t.Errorf("%s: got\n%s(%v, note %q)", tc.name, got.Formatted, got.Err, got.Note)
		}
	}
}

// The same if the default engine cannot keep a comment of a conditional.
func TestCarefulFormattingKeepsBrackets(t *testing.T) {
	const src = unkeepable + "f(\n    a,\n\n    b\n)\n"
	got, err := checkIdempotent(t, formatter.Buildtools, []byte(src), filekind.KindStarlark)
	if err != nil || string(got) != src {
		t.Errorf("got\n%s(%v)", got, err)
	}
}
