package formatter_test

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// A line that holds only a backslash is valid. The statements around it must
// stay apart. The layout of BUCK files removes the line, as buildifier does.
func TestCSTBackslashLines(t *testing.T) {
	for _, tc := range []struct{ name, src, build, buck string }{
		{"between statements", "x = 1\n\\\ny = 2\n", "x = 1\n\\\ny = 2\n", "x = 1\n\ny = 2\n"},
		{"end of a statement", "x = 1 \\\n\ny = 2\n", "x = 1 \\\n\ny = 2\n", "x = 1\n\ny = 2\n"},
		{
			"between loads",
			"load(\"//b\", \"z\", \"y\")\n\\\nload(\"//a\", \"x\")\n",
			"load(\"//a\", \"x\")\n\\\nload(\"//b\", \"y\", \"z\")\n",
			"load(\"//a\", \"x\")\nload(\"//b\", \"y\", \"z\")\n",
		},
		{"CRLF in a string", "x = 'a\\\r\nb'  \r\n", "x = \"a\\\r\nb\"\n", "x = \"a\\\r\nb\"\n"},
	} {
		for kind, want := range map[filekind.Kind]string{filekind.KindBUILD: tc.build, filekind.KindBUCK: tc.buck} {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				out, err := checkIdempotent(t, formatter.CST, []byte(tc.src), kind)
				if err != nil || string(out) != want {
					t.Fatalf("got %q (%v), want %q", out, err, want)
				}
			})
		}
	}
}

// A backslash that does not end its line is an error in Starlark.
func TestCSTRefusesStrayBackslash(t *testing.T) {
	for _, src := range []string{"x = \\ 1\n", "x = 1 \\ \n+ 2\n", "x = 1 \\ # c\n", "x = 1\n\\"} {
		for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBUCK, filekind.KindStarlark} {
			out, err := formatter.CST.Format([]byte(src), "x", kind)
			if out != nil || err == nil || !strings.Contains(err.Error(), "stray backslash") {
				t.Errorf("%s: %q: got %q (%v), want a stray backslash error", kind, src, out, err)
			}
		}
	}
}
