package lsp

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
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
		// go.starlark.net advances a tab by 8-(index%8) columns, indexed by the
		// character position in the line: "\t\t" is 15 wide, "\t" plus 8 spaces 16.
		{name: "double tab is 15 wide", src: "def f(a):\n\t\tif a:\n\t        y = 1\n", want: "def f(a):\n \tif a:\n  \t\t\t\t\t\t\ty = 1\n", hasTabs: true},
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
		case *build.ForStmt:
			fmt.Fprintf(&b, "for(%s)", shapeBuildtools(n.Body))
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
		case *syntax.ForStmt:
			fmt.Fprintf(&b, "for(%s)", shapeStarlark(n.Body))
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

// randomProgram builds a program from block headers and statements. Most
// lines indent with the style chosen for their depth, some with random
// tab/space runs, so the corpus has valid mixes, dedents to no level, and
// indents without a block.
func randomProgram(r *rand.Rand) string {
	randWS := func() string {
		var b strings.Builder
		for i := r.IntN(6); i > 0; i-- {
			b.WriteByte(" \t"[r.IntN(2)])
		}
		return b.String()
	}
	styles := make([]string, 5)
	for i := 1; i < len(styles); i++ {
		styles[i] = styles[i-1] + randWS() + " \t"[r.IntN(2):][:1]
	}
	nl := "\n"
	if r.IntN(5) == 0 {
		nl = "\r\n"
	}
	var b strings.Builder
	depth := 0
	for n := 2 + r.IntN(8); n > 0; n-- {
		ws := styles[depth]
		if r.IntN(4) == 0 {
			ws = randWS()
		}
		switch r.IntN(5) {
		case 0, 1, 2:
			b.WriteString(ws + []string{"if x:", "def f():", "for i in x:"}[r.IntN(3)] + nl)
			depth = min(depth+1, len(styles)-1)
		default:
			b.WriteString(ws + "y = 1" + nl)
			if r.IntN(2) == 0 && depth > 0 {
				depth -= 1 + r.IntN(depth)
			}
		}
	}
	return b.String()
}

// The shadow must give buildtools the nesting go.starlark.net computes (it
// accepts tabs): for a valid program the shadow parses to the same block
// structure or is reported as unsupported; for an invalid one no feature may
// accept the file.
func TestShadowNestingMatchesStarlark(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var valid, unsupported, rejected int
	for range 30000 {
		src := randomProgram(r)
		want, serr := oracleOptions.Parse("g.star", src, 0)
		got := analyzeIndentation([]byte(src))
		if !got.HasTabs {
			continue // space-indented files take the unchanged path
		}
		file, perr := parseStarlarkFile([]byte(src), "g.star", filekind.KindStarlark)
		switch {
		case serr != nil:
			rejected++
			if perr == nil {
				t.Fatalf("Starlark rejects %q (%v) but features would run on it", src, serr)
			}
			if !got.Rejected {
				t.Fatalf("Starlark rejects %q but Rejected is false", src)
			}
		case got.Unsupported:
			unsupported++
			if got.Rejected {
				t.Fatalf("%q: Unsupported and Rejected together", src)
			}
		default:
			valid++
			if perr != nil {
				t.Fatalf("%q, which go.starlark.net accepts, does not parse: %v\nshadow: %q", src, perr, got.Source)
			}
			if g, w := shapeBuildtools(file.Stmt), shapeStarlark(want.Stmts); g != w {
				t.Fatalf("%q: nesting %s, want %s\nshadow: %q", src, g, w, got.Source)
			}
		}
	}
	t.Logf("valid=%d unsupported=%d rejected=%d", valid, unsupported, rejected)
	if valid < 500 || rejected < 500 || unsupported < 1 {
		t.Errorf("corpus too narrow: valid=%d unsupported=%d rejected=%d", valid, unsupported, rejected)
	}
}

func TestRejectedByStarlark(t *testing.T) {
	for _, src := range []string{
		"def f(a):\n\tif a:\n\t\ty = 1\n\t    z = 2\n", // dedent to no outer level
		"\tx = 1\n",                            // indent without a block
		"def f():\n\t\treturn 1\n\treturn 2\n", // 15 then 8 columns
	} {
		got := analyzeIndentation([]byte(src))
		if !got.Rejected || got.Unsupported || string(got.Source) != src {
			t.Errorf("%q: Rejected=%v Unsupported=%v Source=%q", src, got.Rejected, got.Unsupported, got.Source)
		}
		if _, err := parseStarlarkFile([]byte(src), "r.star", filekind.KindStarlark); err == nil {
			t.Errorf("%q: parsed although Starlark rejects it", src)
		}
	}
}
