package lsp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bazelbuild/buildtools/build"
	"go.starlark.net/syntax"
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
		// Each block is consistent; only the file as a whole uses both styles.
		{name: "blocks with different styles", src: "def a():\n\treturn 1\ndef b():\n    return 2\n", want: "def a():\n return 1\ndef b():\n \t\t\treturn 2\n", hasTabs: true},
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

// shape renders the nesting of statements so trees from the two parsers can
// be compared.
func shapeBuildtools(stmts []build.Expr) string {
	var b strings.Builder
	for _, st := range stmts {
		switch n := st.(type) {
		case *build.DefStmt:
			fmt.Fprintf(&b, "def(%s)", shapeBuildtools(n.Body))
		case *build.IfStmt:
			fmt.Fprintf(&b, "if(%s)", shapeBuildtools(n.True))
			if len(n.False) > 0 {
				fmt.Fprintf(&b, "else(%s)", shapeBuildtools(n.False))
			}
		default:
			b.WriteString("s;")
		}
	}
	return b.String()
}

func shapeStarlark(stmts []syntax.Stmt) string {
	var b strings.Builder
	for _, st := range stmts {
		switch n := st.(type) {
		case *syntax.DefStmt:
			fmt.Fprintf(&b, "def(%s)", shapeStarlark(n.Body))
		case *syntax.IfStmt:
			fmt.Fprintf(&b, "if(%s)", shapeStarlark(n.True))
			if len(n.False) > 0 {
				fmt.Fprintf(&b, "else(%s)", shapeStarlark(n.False))
			}
		default:
			b.WriteString("s;")
		}
	}
	return b.String()
}

// The shadow must give buildtools the nesting that go.starlark.net, which
// accepts tabs, computes. Programs are generated from every combination of
// indentation styles for the first two block levels.
func TestShadowNestingMatchesStarlark(t *testing.T) {
	styles := []string{"\t", " ", "  ", "    ", "\t    ", "  \t"}
	compared := 0
	for _, outer := range styles {
		for _, inner := range styles {
			for _, second := range styles {
				// Two sibling functions with their own styles, and a nested if.
				src := "def a(x):\n" + outer + "if x:\n" + outer + inner + "y = 1\n" + outer + "z = 2\n" +
					"def b(x):\n" + second + "if x:\n" + second + inner + "y = 1\n" + "w = 3\n"
				want, err := syntax.Parse("g.star", src, 0)
				if err != nil {
					continue // go.starlark.net rejects this mix itself
				}
				got := analyzeIndentation([]byte(src))
				if got.Unsupported {
					continue // reported with a diagnostic
				}
				file, err := build.ParseDefault("g.star", got.Source)
				if err != nil {
					t.Errorf("styles %q %q %q: shadow does not parse: %v\nsource: %q", outer, inner, second, err, src)
					continue
				}
				compared++
				if g, w := shapeBuildtools(file.Stmt), shapeStarlark(want.Stmts); g != w {
					t.Errorf("styles %q %q %q: nesting %s, want %s\nsource: %q", outer, inner, second, g, w, src)
				}
			}
		}
	}
	if compared < 50 {
		t.Errorf("only %d combinations were compared; the generator is too restrictive", compared)
	}
}
