package formatter_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

func formatDefault(src string, kind filekind.Kind) *formatter.Result {
	return formatter.FormatSource(formatter.Default, []byte(src), "x.star", kind)
}

// Plain files that buildtools cannot read are cleaned lightly, with a note.
func TestDefaultFormatsLightly(t *testing.T) {
	for _, tc := range []struct{ name, src, want, reason string }{
		{"tabs", "def f(a):\n\treturn  a  \n\n\n\n\nx=1", "def f(a):\n\treturn  a\n\n\nx=1\n", "tab indentation"},
		{"bytes", "y=1\nx = b'a'  \n", "y=1\nx = b'a'\n", "a bytes literal"},
		{"exponent", "x = 1.e3  \n", "x = 1.e3\n", "a floating-point exponent without fractional digits"},
		{"tabs only at line ends", "x = 1if a else 2\n\t\n", "x = 1if a else 2\n", "this file"},
		{"carriage returns", "\rx = b'a'\r", "\nx = b'a'\n", "a bytes literal"},
		{"keyword behind a number", "x = 1if a else 2  \n", "x = 1if a else 2\n", "this file"},
		{"byte order mark", "\ufeffx = b'a'  \n", "\ufeffx = b'a'\n", "a bytes literal"},
		{"annotation and tabs", "def f(a: int):\n\treturn a  \n", "def f(a: int):\n\treturn a\n", "tab indentation"},
		{"load stays in place", "f()  \nload('m', 'x')\nx(b'a')\n", "f()\nload('m', 'x')\nx(b'a')\n", "a bytes literal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []filekind.Kind{filekind.KindStarlark, filekind.KindUnknown, filekind.KindSkyI} {
				for _, src := range []string{tc.src, tc.want} {
					got := formatDefault(src, kind)
					if got.Err != nil || string(got.Formatted) != tc.want {
						t.Fatalf("%s: got %q (%v), want %q", kind, got.Formatted, got.Err, tc.want)
					}
					if !strings.HasSuffix(got.Note, "cannot read "+tc.reason) || got.Engine != "cst" {
						t.Errorf("%s: note %q, engine %s", kind, got.Note, got.Engine)
					}
				}
			}
		})
	}
}

// Files of Bazel and Buck2 are refused as before, and so is a plain file with
// an explicit engine.
func TestDefaultFormatsLightlyOnlyPlainFiles(t *testing.T) {
	const src = "def f(a):\n\treturn a\n"
	for _, k := range propertyKinds {
		got := formatDefault(src, k.kind)
		if plain := k.kind == filekind.KindStarlark; (got.Err == nil) != plain || (got.Note != "") != plain {
			t.Errorf("%s: error %v, note %q", k.kind, got.Err, got.Note)
		}
	}
	if got := formatter.FormatSource(formatter.Buildtools, []byte(src), "x.star", filekind.KindStarlark); got.Err == nil {
		t.Error("the buildtools engine formats tabs")
	}
}

// What buildtools can read is formatted fully, without a note.
func TestDefaultFormatsFully(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"spaces", "def f(a):\n  return  a\n", "def f(a):\n    return a\n"},
		{"tab inside brackets", "x = [\n\t1]\n", "x = [\n    1,\n]\n"},
		{"clean line ends are enough", "x=1\ry=2\r", "x = 1\ny = 2\n"},
	} {
		for _, src := range []string{tc.src, tc.want} {
			got := formatDefault(src, filekind.KindStarlark)
			if got.Err != nil || string(got.Formatted) != tc.want || got.Note != "" || got.Engine != "buildtools" {
				t.Errorf("%s: got %q, %+v, want %q", tc.name, got.Formatted, got, tc.want)
			}
		}
	}
}

// The full formatter breaks a file with a comment in an index. Neither the CST
// engine nor an error of go.starlark.net may hide that.
func TestDefaultReportsInvalidOutput(t *testing.T) {
	for _, src := range []string{
		"x[1, # d\n2]\n",
		"x[010, # d\n2]\n",      // go.starlark.net refuses 010
		"y = 1\rx[1, # d\n2]\n", // buildtools reads it only with clean line ends
	} {
		got := formatDefault(src, filekind.KindStarlark)
		if !errors.Is(got.Err, formatter.ErrInvalidFormattedOutput) || got.Formatted != nil || got.Note != "" {
			t.Errorf("%q: got %q, note %q (%v)", src, got.Formatted, got.Note, got.Err)
		}
	}
}

// The CST parser accepts some of these programs.
func TestDefaultRefusesInvalidPlainFiles(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"x = 1\n)\n", "x.star:2:1: unexpected ')'"},
		{"y = 1\n    x = 2\n", "x.star:2:5: got indent"},
		{"def f():\n", "x.star:2:1: got end of file, want indent"},
		{"def f():\n\tx = b'a' +\n", "x.star:2:12: got newline"},
		{"x = '\u96ea' 'a'\n", "x.star:1:9: got string literal"},
		{"f(a b)\n", "x.star:1:5: got identifier"},
		{"f(a in in)\n", "x.star:1:8: got in"},
		{"a = b = 1\n", "x.star:1:7: got '='"},
		{"f() \"\"\"a\nb\"\"\"\n", "x.star:1:5: got string literal"},
		{"{x: 1, 2}\n", "x.star:1:9: got '}'"},
		{",\n", "x.star:1:1: got ','"},
		{"x = 1\nwhile a:\n    f()\n", "x.star:2:1: syntax error: unsupported Starlark statement: while"},
		{"x = '\xff'\n", "invalid UTF-8"},
		{"x = '\\\u00e9'\n", "invalid non-ASCII escape"}, // go.starlark.net shows half of the character
	} {
		got := formatDefault(tc.src, filekind.KindStarlark)
		if got.Err == nil || got.Formatted != nil || got.Note != "" || !strings.Contains(got.Err.Error(), tc.want) {
			t.Errorf("%q: got %q (%v), want %q", tc.src, got.Formatted, got.Err, tc.want)
		}
	}
}
