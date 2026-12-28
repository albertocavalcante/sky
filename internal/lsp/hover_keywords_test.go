package lsp

import (
	"path/filepath"
	"strings"
	"testing"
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
