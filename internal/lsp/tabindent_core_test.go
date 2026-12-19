package lsp

import (
	"testing"

	"github.com/bazelbuild/buildtools/build"
)

func TestAnalyzeIndentation(t *testing.T) {
	tests := []struct {
		name        string
		src         string
		want        string // shadow source
		hasTabs     bool
		unsupported bool
		line        int
	}{
		{name: "no tabs is returned unchanged", src: "def f():\n    return 1\n", want: "def f():\n    return 1\n"},
		{name: "one level", src: "def f():\n\treturn 1\n", want: "def f():\n return 1\n", hasTabs: true},
		{name: "two levels", src: "def f(a):\n\tif a:\n\t\treturn 1\n", want: "def f(a):\n if a:\n  return 1\n", hasTabs: true},
		{name: "tabs in brackets are not indentation", src: "x = [\n\t1,\n]\n", want: "x = [\n\t1,\n]\n"},
		{name: "tabs in a docstring are kept", src: "def f():\n\t\"\"\"a\n\tb\"\"\"\n", want: "def f():\n \"\"\"a\n\tb\"\"\"\n", hasTabs: true},
		{name: "backslash continuation", src: "x = 1 + \\\n\t2\ndef f():\n\treturn x\n", want: "x = 1 + \\\n\t2\ndef f():\n return x\n", hasTabs: true},
		{name: "comment lines are ignored", src: "def f():\n# c\n\t# c\n\treturn 1\n", want: "def f():\n# c\n\t# c\n return 1\n", hasTabs: true},
		{name: "crlf", src: "def f():\r\n\treturn 1\r\n", want: "def f():\r\n return 1\r\n", hasTabs: true},
		// Width 12 ranks 2: two spaces, the rest padding that buildtools ignores.
		{name: "tab then spaces", src: "def f(a):\n\tif a:\n\t    return 1\n", want: "def f(a):\n if a:\n  \t\t\treturn 1\n", hasTabs: true},
		// Two spaces and a tab reach column 8, one level deep.
		{name: "spaces then tab", src: "def f():\n  \treturn 1\n", want: "def f():\n \t\treturn 1\n", hasTabs: true},
		{name: "four spaces then a tab cannot be rewritten", src: "def f(a):\n    if a:\n\treturn 1\n", want: "def f(a):\n    if a:\n\treturn 1\n", hasTabs: true, unsupported: true, line: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := analyzeIndentation([]byte(tt.src))
			if string(got.Source) != tt.want {
				t.Errorf("Source = %q, want %q", got.Source, tt.want)
			}
			if len(got.Source) != len(tt.src) {
				t.Errorf("length changed: %d -> %d", len(tt.src), len(got.Source))
			}
			if got.HasTabs != tt.hasTabs || got.Unsupported != tt.unsupported || (tt.unsupported && got.Line != tt.line) {
				t.Errorf("HasTabs/Unsupported/Line = %v/%v/%d, want %v/%v/%d", got.HasTabs, got.Unsupported, got.Line, tt.hasTabs, tt.unsupported, tt.line)
			}
			if !tt.unsupported {
				if _, err := build.ParseDefault("t.star", got.Source); err != nil {
					t.Errorf("shadow does not parse: %v", err)
				}
			}
		})
	}
}
