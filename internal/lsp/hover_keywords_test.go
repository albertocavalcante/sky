package lsp

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestHoverKeywords(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	s, _ := projectServer(t)
	root := t.TempDir()
	for _, tt := range []struct {
		keyword, src string // | marks the cursor
	}{
		{"def", "d|ef f():\n    pass\n"},
		{"if", "def f(x):\n    i|f x:\n        pass\n"},
		{"for", "def f(x):\n    fo|r y in x:\n        pass\n"},
		{"for", "x = [y fo|r y in z]\n"},
		{"return", "def f():\n    retu|rn 1\n"},
		{"break", "def f(x):\n    for y in x:\n        bre|ak\n"},
		{"continue", "def f(x):\n    for y in x:\n        conti|nue\n"},
		{"pass", "def f():\n    pass|\n"},
		{"load", "lo|ad(\":lib.bzl\", \"x\")\n"},
		// The file need not parse.
		{"def", "de|f f(\n"},
		{"return", "def f():\n    return| (\n"},
		// Positions are UTF-16 code units, after a BOM and with CRLF.
		{"if", "x = [\"\U0001F600\" i|f y else z]\n"},
		{"def", "\ufeffd|ef f():\r\n    pass\r\n"},
		{"pass", "\ufeffdef f():\r\n    pa|ss\r\n"},
	} {
		for _, file := range []string{"a.star", "BUILD.bazel", "defs.bzl", "BUCK"} {
			before, after, _ := strings.Cut(tt.src, "|")
			line, col := offsetToPosition(before+after, len(before))
			got := hoverAt(t, s, pathToURI(filepath.Join(root, file)), before+after, int(line), int(col))
			if !strings.HasPrefix(got, "```starlark\n"+tt.keyword+"\n```\n\n") {
				t.Errorf("%s: hover in %q = %q, want help for %s", file, tt.src, got, tt.keyword)
			}
		}
	}
}

func TestHoverKeywordsOnlyOnKeywords(t *testing.T) {
	s, _ := projectServer(t)
	uri := pathToURI(filepath.Join(t.TempDir(), "a.star"))
	for _, src := range []string{
		"# de|f\n",
		"x = \"retu|rn\"\n",
		"\"\"\"\nfo|r\n\"\"\"\n",
		"x = \"unclosed pa|ss\n",
		"x = y.lo|ad\n",
		"x = y . pa|ss\n",
		"de|fine()\n",
		"x = 1 whi|le\n",
	} {
		before, after, _ := strings.Cut(src, "|")
		line, col := offsetToPosition(before+after, len(before))
		if got := hoverAt(t, s, uri, before+after, int(line), int(col)); strings.HasPrefix(got, "```starlark\n") {
			t.Errorf("hover in %q = %q, want no keyword help", src, got)
		}
	}
}

func TestKeywordHoverRange(t *testing.T) {
	for _, tt := range []struct {
		src, word  string
		line, char uint32
		start, end uint32
		want       bool
	}{
		{"x = [\"\U0001F600\" if y else z]\n", "if", 0, 11, 10, 12, true},
		{"\ufeffdef f():\r\n", "def", 0, 2, 1, 4, true},
		{"def f():\n    pass\n", "pass", 1, 8, 4, 8, true},
		// Far to the right of the last word, the cursor is not on it.
		{"def f():\n    pass\n", "pass", 1, 40, 0, 0, false},
	} {
		got := keywordHover(&Document{Content: tt.src}, tt.word, protocol.Position{Line: tt.line, Character: tt.char})
		if (got != nil) != tt.want {
			t.Errorf("%q at %d: hover = %v, want one: %v", tt.src, tt.char, got, tt.want)
			continue
		}
		want := protocol.Range{
			Start: protocol.Position{Line: tt.line, Character: tt.start},
			End:   protocol.Position{Line: tt.line, Character: tt.end},
		}
		if got != nil && got.Range != want {
			t.Errorf("%q: range = %v, want %v", tt.src, got.Range, want)
		}
	}
}

func TestKeywordHoverExamplesParse(t *testing.T) {
	for word, help := range keywordDocs {
		if _, err := build.ParseDefault("example.star", []byte(help.example)); err != nil {
			t.Errorf("%s: %v", word, err)
		}
		if tree := parser.ParseFile([]byte(help.example)); len(tree.Diagnostics()) != 0 {
			t.Errorf("%s: %v", word, tree.Diagnostics())
		}
	}
}
