package buildtools

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/sametree"
)

// brokenLayouts have fixes for one statement that also change its layout, so
// that the edits of two fixes both hold the layout change, or meet at it.
var brokenLayouts = []struct{ name, src, want string }{
	{
		name: "statement behind a comment",
		src:  "def m():  # Skylark macro\n\n    v2 = PACKAGE_NAME\n    return v2\n",
		want: "def m():  # Starlark macro\n    v2 = native.package_name()\n    return v2\n",
	},
	{
		name: "arguments on several lines",
		src:  "t(a = attr.label(\n    cfg = \"host\"), b = ctx.attr.dep.output_group(\"x\"))\n",
		want: "t(a = attr.label(\n    cfg = \"exec\",\n), b = ctx.attr.dep[OutputGroupInfo](\"x\"))\n",
	},
	{
		name: "blank line in a block",
		src:  "def f():\n    if PACKAGE_NAME:\n\n        x = REPOSITORY_NAME\n        return x\n",
		want: "def f():\n    if native.package_name():\n        x = native.repository_name()\n        return x\n",
	},
}

func TestFixesOfOneStatementKeepIt(t *testing.T) {
	for _, tc := range brokenLayouts {
		for _, ending := range []string{"\n", "\r\n"} {
			t.Run(fmt.Sprintf("%s %q", tc.name, ending), func(t *testing.T) {
				src, want := strings.ReplaceAll(tc.src, "\n", ending), strings.ReplaceAll(tc.want, "\n", ending)
				got, _, err := defaultRulesDriver(t).FixContent(context.Background(), "a.bzl", []byte(src), 10)
				if err != nil {
					t.Fatal(err)
				}
				if string(got.FixedContent) != want {
					t.Errorf("fixed =\n%s\nwant\n%s", got.FixedContent, want)
				}
			})
		}
	}
}

// Each fix must also be right alone: an editor applies them one by one.
func TestEachFixOfOneStatementParses(t *testing.T) {
	for _, tc := range brokenLayouts {
		fixes := 0
		findings, err := defaultRulesDriver(t).RunContent("a.bzl", []byte(tc.src))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range findings {
			if f.Replacement != nil {
				fixes++
				strictTree(t, applyOne(tc.src, f.Replacement))
			}
		}
		if fixes < 2 {
			t.Errorf("%s: %d fixes, want two or more", tc.name, fixes)
		}
	}
}

// strictTree parses src with go.starlark.net, which refuses more than buildtools.
func strictTree(t *testing.T, src string) []syntax.Stmt {
	t.Helper()
	f, err := annotation.Parse(&syntax.FileOptions{}, "a.bzl", []byte(src), 0, annotation.Buck2)
	if err != nil {
		t.Fatalf("%v in\n%s", err, src)
	}
	return f.Stmts
}

// fixOneByOne applies one fix, lints again, and so on. No two edits meet.
func fixOneByOne(t *testing.T, d *linter.Driver, path, src string) string {
	t.Helper()
	for range 100 {
		findings, err := d.RunContent(path, []byte(src))
		if err != nil {
			t.Fatalf("%v in\n%s", err, src)
		}
		i := slices.IndexFunc(findings, func(f linter.Finding) bool { return f.Replacement != nil })
		if i < 0 {
			return src
		}
		src = applyOne(src, findings[i].Replacement)
	}
	t.Fatalf("no end of fixes:\n%s", src)
	return ""
}

// untidy returns src with one departure from the formatter's layout, at each
// place in turn.
func untidy(src string) []string {
	var out []string
	for _, r := range [][2]string{
		{"\n", "\n\n"},
		{"\n", "  \n"},
		{", ", ",\n          "},
		{"(", "(\n          "},
		{")", ",\n          )"},
		{"[", "[ "},
		{" = ", "  =  "},
		{":\n", " :\n"},
	} {
		for i := range src {
			if rest, ok := strings.CutPrefix(src[i:], r[0]); ok {
				out = append(out, src[:i]+r[1]+rest)
			}
		}
	}
	return out
}

// Fixing all at once must give the program that fixing one by one gives.
func TestFixesTogetherAreFixesOneByOne(t *testing.T) {
	t.Parallel()
	for name, tidy := range map[string]string{
		"names":     "def f():  # Skylark\n    a = PACKAGE_NAME  # Skylark\n    if REPOSITORY_NAME:\n        # Skylark\n        return PACKAGE_NAME\n    return [PACKAGE_NAME, REPOSITORY_NAME]\n",
		"header":    "def f():  # Skylark\n    a = PACKAGE_NAME\n    return a\n",
		"block":     "def f():\n    if PACKAGE_NAME:\n        x = REPOSITORY_NAME\n        return x\n",
		"output":    "t(a = attr.label(cfg = \"host\"), b = ctx.attr.dep.output_group(\"x\"))\n",
		"call":      "f(a = attr.label(cfg = \"host\"), b = g(REPOSITORY_NAME, PACKAGE_NAME), c = attr.label(cfg = \"host\"))\n",
		"attr":      "a = attr.label_list(non_empty = True, single_file = True, cfg = \"host\")  # Skylark\nb = PACKAGE_NAME\n",
		"nested":    "a = attr.label(cfg = \"data\", default = attr.label(cfg = \"data\"), x = [attr.label(cfg = \"data\"), PACKAGE_NAME])\n",
		"dict":      "a = {\"b\": PACKAGE_NAME, \"a\": REPOSITORY_NAME, \"c\": {\"e\": 1, \"d\": attr.label(cfg = \"host\")}}\n",
		"loads":     "load(\":a.bzl\", \"a\")\nload(\":a.bzl\", \"b\", \"c\")\nload(\":b.bzl\", \"d\")\n\nc(PACKAGE_NAME)\n",
		"same line": "a = PACKAGE_NAME; b = REPOSITORY_NAME; c = PACKAGE_NAME\nd = PACKAGE_NAME\n",
		"one line":  "def f(ctx): a = ctx.attr.dep.output_group(\"x\"); return PACKAGE_NAME, a\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, src := range append(untidy(tidy), tidy) {
				if _, err := annotation.Parse(&syntax.FileOptions{}, "a.bzl", []byte(src), 0, annotation.Buck2); err != nil {
					continue // such as a line break behind a keyword's "="
				}
				for _, d := range []*linter.Driver{defaultRulesDriver(t), allRulesDriver(t)} {
					got, _, err := d.FixContent(context.Background(), "a.bzl", []byte(src), 10)
					if err != nil {
						t.Errorf("%v in\n%s", err, src)
						continue
					}
					fixed, want := string(got.FixedContent), fixOneByOne(t, d, "a.bzl", src)
					if !sametree.Equal(strictTree(t, fixed), strictTree(t, want), sametree.Options{}) {
						t.Errorf("source:\n%s\nfixed together:\n%s\none by one:\n%s", src, fixed, want)
					}
					if a, b := strings.Count(fixed, "#"), strings.Count(src, "#"); a != b {
						t.Errorf("%d comments, want %d:\n%s", a, b, fixed)
					}
				}
			}
		})
	}
}

// Fixes of a formatted statement do not need a pass each.
func TestManyFixesOfOneStatement(t *testing.T) {
	const n = 60
	var b strings.Builder
	b.WriteString("def f():\n\n")
	for i := range n {
		fmt.Fprintf(&b, "    x%d = PACKAGE_NAME\n", i)
	}
	b.WriteString("    return x0\n")
	before := stats.fixes.Load()
	got, _, err := defaultRulesDriver(t).FixContent(context.Background(), "a.bzl", []byte(b.String()), 10)
	if err != nil {
		t.Fatal(err)
	}
	if c := strings.Count(string(got.FixedContent), "native.package_name()\n"); c != n {
		t.Errorf("%d fixes, want %d", c, n)
	}
	// Other tests do not run at the same time. The first pass fixes one and the
	// layout, the second the rest.
	if fixes := stats.fixes.Load() - before; fixes > 3*n {
		t.Errorf("%d fix computations for %d findings", fixes, n)
	}
}

func TestFirstPlace(t *testing.T) {
	for _, tc := range []struct {
		src        string
		start, end int
		text       string
		want       int
	}{
		{"f(a, a)", 3, 6, "", 2}, // "a, " or ", a"
		{"f(a, a, a)", 6, 9, "", 2},
		{"x\n\n\ny", 3, 4, "", 1},     // any of the line breaks
		{"aaaa", 4, 4, "a", 0},        // back to the start of the file
		{"f(aba)", 5, 5, "ba", 2},     // f(ababa)
		{"f(a, a)", 5, 6, "b", 5},     // a replacement has one place
		{"single_file", 0, 0, "x", 0}, // nothing in front
	} {
		if got := firstPlace([]byte(tc.src), tc.start, tc.end, tc.text); got != tc.want {
			t.Errorf("firstPlace(%q, %d, %d, %q) = %d, want %d", tc.src, tc.start, tc.end, tc.text, got, tc.want)
		}
	}
}

// A fix claims all of a statement that is not formatted. In a formatted one, it
// claims every place that its edit could have.
func TestFixScopes(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"not formatted", "x = 1\nf(a  =  PACKAGE_NAME)\ny = 2\n", "f(a  =  PACKAGE_NAME)\n"},
		{"formatted", "x = 1\nf(a = PACKAGE_NAME)\ny = 2\n", "PACKAGE_NAME"},
		{"formatted, two places", "a = attr.label(cfg = \"data\", cc = 1)\n", "cfg = \"data\", c"},
		{"removed statement", "load(\":a.bzl\", \"a\")\nload(\":b.bzl\", \"b\")\n\nb()\n", "load(\":a.bzl\", \"a\")\n"},
	} {
		for _, bom := range []string{"", "\ufeff"} {
			src := bom + tc.src
			findings, err := allRulesDriver(t).RunContent("a.bzl", []byte(src))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, f := range findings {
				if r := f.Replacement; r != nil {
					got = append(got, src[r.ScopeStart:r.ScopeEnd])
				}
			}
			if !slices.Equal(got, []string{tc.want}) {
				t.Errorf("%s, byte order mark %q: scopes %q, want %q", tc.name, bom, got, tc.want)
			}
		}
	}
}

func TestSameProgram(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"x  =  1\n", "x = 1\n", true},
		{"x = 1\n", "x = 2\n", false},
		{"x = 1\ny = 2\n", "x = 1  # y = 2\n", false},
		{"x = 1\n", "x = (\n", false},
		{"x = (\n", "x = 1\n", true}, // cannot compare
	} {
		if got := sameProgram("a.bzl", []byte(tc.a), []byte(tc.b)); got != tc.want {
			t.Errorf("sameProgram(%q, %q) = %t", tc.a, tc.b, got)
		}
	}
}
