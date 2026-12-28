package formatter_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

var allKinds = []filekind.Kind{
	filekind.KindBUILD, filekind.KindWORKSPACE, filekind.KindMODULE, filekind.KindBzl, filekind.KindBzlmod,
	filekind.KindScl, filekind.KindREPO, filekind.KindVENDOR, filekind.KindBUCK, filekind.KindBzlBuck, filekind.KindBuckconfig,
	filekind.KindStarlark, filekind.KindSkyI, filekind.KindUnknown,
}

// Both engines sort a list with "# keep sorted", in all files of Bazel and Buck2 and in
// no others.
func TestKeepSorted(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"first element", "x = [\n    # keep sorted\n    \"b\",\n    \"a\",\n]\n", "x = [\n    # keep sorted\n    \"a\",\n    \"b\",\n]\n"},
		{"assignment", "# keep sorted\nx = [\n    \"b\",\n    \"a\",\n]\n", "# keep sorted\nx = [\n    \"a\",\n    \"b\",\n]\n"},
		{"argument", "r(\n    # keep sorted\n    other = [\n        \"b\",\n        \"a\",\n    ],\n)\n", "r(\n    # keep sorted\n    other = [\n        \"a\",\n        \"b\",\n    ],\n)\n"},
		{"dict", "x = {\n    \"k\": [\n        # keep sorted\n        \"b\",\n        \"a\",\n    ],\n}\n", "x = {\n    \"k\": [\n        # keep sorted\n        \"a\",\n        \"b\",\n    ],\n}\n"},
		{"repeated", "x = [\n    # keep sorted\n    \"b\",\n    \"a\",\n    \"b\",  # why b\n]\n", "x = [\n    # keep sorted\n    \"a\",\n    \"b\",  # why b\n]\n"},
		{"argument that is always sorted", "r(\n    srcs = [\n        \"c\",  # keep sorted\n        \"a\",\n        \"a\",\n    ],\n)\n", "r(\n    srcs = [\n        \"a\",\n        \"c\",  # keep sorted\n    ],\n)\n"},
		{"no mark", "x = [\n    # sorted\n    \"b\",\n    \"a\",\n]\n", ""},
	} {
		for _, kind := range allKinds {
			want := tc.want
			if want == "" || !kind.IsBazel() && !kind.IsBuck() {
				want = tc.src
			}
			for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
				out, err := checkIdempotent(t, engine, []byte(tc.src), kind)
				if err != nil || string(out) != want {
					t.Errorf("%s, %s, %s: got\n%s(%v)\nwant\n%s", tc.name, kind, engine.Name(), out, err, want)
				}
			}
		}
	}
}

// In build files, srcs is sorted without the comment, too. That can move a string with the
// comment to the first place.
func TestKeepSortedAfterArgument(t *testing.T) {
	const src = "r(\n    srcs = [\n        \"c\",\n        \"c\",\n        \"a\",  # keep sorted\n    ],\n)\n"
	const want = "r(\n    srcs = [\n        \"a\",  # keep sorted\n        \"c\",\n    ],\n)\n"
	for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindWORKSPACE, filekind.KindMODULE} {
		for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
			out, err := checkIdempotent(t, engine, []byte(src), kind)
			if err != nil || string(out) != want {
				t.Errorf("%s, %s: got\n%s(%v)\nwant\n%s", kind, engine.Name(), out, err, want)
			}
		}
	}
}

// Formatting can move the comment to a place where it marks other lists than before. The
// check of the output must not depend on that, or on the seed of its hash.
func TestKeepSortedInMovedComment(t *testing.T) {
	for _, tc := range []struct {
		src, want string // want is empty if the engines differ
	}{
		{"f(a = [  # keep sorted\n    [\"b\", \"a\"], [\"d\", \"c\"],\n])\n", "f(a = [\n    # keep sorted\n    [\"a\", \"b\"],\n    [\"d\", \"c\"],\n])\n"},
		{"f(  # keep sorted\n    a = [\"b\", \"a\"], b = [\"d\", \"c\"])\n", "f(\n    # keep sorted\n    a = [\"a\", \"b\"],\n    b = [\"d\", \"c\"],\n)\n"},
		{"x = {  # keep sorted\n    \"k\": [\"b\", \"a\"], \"j\": [\"d\", \"c\"],\n}\n", "x = {\n    # keep sorted\n    \"k\": [\"a\", \"b\"],\n    \"j\": [\"d\", \"c\"],\n}\n"},
		{"x = (  # keep sorted\n    [\"b\", \"a\"])\n", "x = (\n    # keep sorted\n    [\"a\", \"b\"]\n)\n"},
		{"x = y[  # keep sorted\n    [\"b\", \"a\"]]\n", ""},
		{"x = y[  # keep sorted\n    f([\"b\", \"a\"])]\n", ""},
		{"x = y[  # keep sorted\n    f(a = [\"z\", \"y\"], b = [\"d\", \"c\"])]\n", ""},
		{"x = g(y[  # keep sorted\n    [\"b\", \"a\"]],  # other\n    1)\n", ""},
	} {
		if tc.want != "" {
			out, err := formatter.Buildtools.Format([]byte(tc.src), "test.bzl", filekind.KindBzl)
			if err != nil || string(out) != tc.want {
				t.Errorf("default engine: got\n%s(%v)\nwant\n%s", out, err, tc.want)
			}
		}
		for range 30 {
			out, err := formatter.CST.Format([]byte(tc.src), "test.bzl", filekind.KindBzl)
			if err != nil || tc.want != "" && string(out) != tc.want {
				t.Errorf("%s: got\n%s(%v)\nwant\n%s", tc.src, out, err, tc.want)
				break
			}
		}
	}
}

// The comment behind "c" moves in front of the parentheses. In build files, the default
// engine removes them.
func TestKeepSortedInFrontOfParentheses(t *testing.T) {
	const src = "x = [\n    \"c\",  # keep sorted\n    \"a\",\n    (\"d\"),\n]\n"
	const want = "x = [\n    \"a\",\n    \"c\",  # keep sorted\n    (\"d\"),\n]\n"
	for _, kind := range allKinds {
		if !kind.IsBazel() && !kind.IsBuck() {
			continue
		}
		for _, engine := range []formatter.Engine{formatter.Buildtools, formatter.CST} {
			out, err := checkIdempotent(t, engine, []byte(src), kind)
			if err != nil || string(out) != want && string(out) != strings.Replace(want, `("d")`, `"d"`, 1) {
				t.Errorf("%s, %s: got\n%s(%v)\nwant\n%s", kind, engine.Name(), out, err, want)
			}
		}
	}
}

// keptLists writes files with lists and comments that can ask for sorting.
type keptLists struct {
	*rand.Rand
	comments int
}

func (g *keptLists) pick(texts ...string) string { return texts[g.IntN(len(texts))] }

func (g *keptLists) comment() string {
	g.comments++
	return fmt.Sprintf("# %d%s", g.comments, g.pick("", "", " keep sorted", " Keep Sorted: why", " do not sort"))
}

func (g *keptLists) list(indent string, depth int) string {
	var sb strings.Builder
	sb.WriteString("[\n")
	for range 1 + g.IntN(5) {
		if g.IntN(4) == 0 {
			sb.WriteString(indent + "    " + g.comment() + "\n")
		}
		item := g.pick(`"a"`, `"b"`, `"c"`, `"a.b"`, `"b-a"`, `":a"`, `":b"`, `"B"`, `"@x"`, `"v"`)
		if g.IntN(8) == 0 {
			item = g.pick("(", "((") + item
			item += strings.Repeat(")", strings.Count(item, "("))
		}
		if g.IntN(8) == 0 {
			item = "v"
			if depth > 0 {
				item = g.value(indent+"    ", depth-1)
			}
		}
		sb.WriteString(indent + "    " + item + ",")
		if g.IntN(4) == 0 {
			sb.WriteString("  " + g.comment())
		}
		sb.WriteString("\n")
	}
	if g.IntN(8) == 0 {
		sb.WriteString(indent + "    " + g.comment() + "\n")
	}
	return sb.String() + indent + "]"
}

func (g *keptLists) dict(indent string, depth int) string {
	var sb strings.Builder
	sb.WriteString("{\n")
	for i := range 1 + g.IntN(2) {
		if g.IntN(3) == 0 {
			sb.WriteString(indent + "    " + g.comment() + "\n")
		}
		fmt.Fprintf(&sb, "%s    \"k%d\": %s,\n", indent, i, g.value(indent+"    ", depth))
	}
	return sb.String() + indent + "}"
}

func (g *keptLists) value(indent string, depth int) string {
	if depth == 0 {
		return g.list(indent, 0)
	}
	switch g.IntN(6) {
	case 0:
		return g.list(indent, depth-1) + " + " + g.list(indent, depth-1)
	case 1:
		return "select(" + g.dict(indent, depth-1) + ")"
	case 2:
		return g.dict(indent, depth-1)
	case 3:
		return "f(\n" + indent + "    " + g.comment() + "\n" + indent + "    a = " + g.list(indent+"    ", depth-1) + ",\n" + indent + ")"
	}
	return g.list(indent, depth-1)
}

func (g *keptLists) file() string {
	var sb strings.Builder
	for i := range 1 + g.IntN(3) {
		indent := ""
		if g.IntN(4) == 0 {
			fmt.Fprintf(&sb, "def f%d():\n", i)
			indent = "    "
		}
		if g.IntN(3) == 0 {
			sb.WriteString(indent + g.comment() + "\n" + g.pick("", "", "\n"))
		}
		fmt.Fprintf(&sb, "%sx%d = %s", indent, i, g.value(indent, 2))
		if g.IntN(4) == 0 {
			sb.WriteString("  " + g.comment())
		}
		sb.WriteString("\n")
		if g.IntN(6) == 0 {
			sb.WriteString(indent + g.comment() + "\n")
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// stringsInLists returns the items of each list with their comments. The layout of the
// engines differs.
func stringsInLists(t *testing.T, src []byte) []string {
	t.Helper()
	f, err := build.ParseDefault("test", src)
	if err != nil {
		t.Fatal(err)
	}
	var lists []string
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		list, ok := e.(*build.ListExpr)
		if !ok {
			return
		}
		var sb strings.Builder
		for _, item := range list.List {
			// In build files, buildtools removes parentheses, and the CST engine does not.
			before, suffix := item.Comment().Before, item.Comment().Suffix
			for {
				parens, ok := item.(*build.ParenExpr)
				if !ok {
					break
				}
				item = parens.X
				before = slices.Concat(before, item.Comment().Before)
				suffix = slices.Concat(item.Comment().Suffix, suffix)
			}
			for _, c := range before {
				sb.WriteString(c.Token + "\n")
			}
			if s, ok := item.(*build.StringExpr); ok {
				sb.WriteString(s.Token)
			} else {
				fmt.Fprintf(&sb, "%T", item)
			}
			for _, c := range suffix {
				sb.WriteString("  " + c.Token)
			}
			sb.WriteString("\n")
		}
		lists = append(lists, sb.String())
	})
	return lists
}

// leftAlone reports whether the engines may differ in a list. Sorting it moves a comment,
// after which the next run of buildtools removes more strings. The default engine runs
// until nothing changes, so it removes them. The CST engine leaves such a list as it is.
//
// So got must be the source, and want must have fewer strings than one run leaves: one of
// each in every section.
func leftAlone(src, got, want string) bool {
	if got != src {
		return false
	}
	oneRun := 0
	section := map[string]bool{}
	for line := range strings.Lines(src) {
		item, _, _ := strings.Cut(line, "  #")
		switch {
		case strings.HasPrefix(line, "#"), strings.HasPrefix(line, "*"): // a comment, or no string
			clear(section)
		case !section[strings.TrimSpace(item)]:
			section[strings.TrimSpace(item)] = true
			oneRun++
		}
	}
	return strings.Count("\n"+want, "\n\"") < oneRun
}

func TestEnginesDifferInMovedComment(t *testing.T) {
	const src = "# keep sorted\nx = [\n    \"c\",  # keep sorted\n    \"a\",\n    # s\n    \"c\",\n]\n"
	const sorted = "# keep sorted\nx = [\n    \"a\",\n    # s\n    \"c\",  # keep sorted\n]\n"
	for _, tc := range []struct {
		engine formatter.Engine
		want   string
	}{{formatter.CST, src}, {formatter.Buildtools, sorted}} {
		got, err := tc.engine.Format([]byte(src), "test", filekind.KindBzl)
		if err != nil || string(got) != tc.want {
			t.Errorf("got\n%s(%v)\nwant\n%s", got, err, tc.want)
		}
	}
}

func TestEnginesSortTheSameLists(t *testing.T) {
	files := 300
	if testing.Short() {
		files = 30
	}
	sorted := map[filekind.Kind]int{}
	for seed := range uint64(files) {
		src := (&keptLists{Rand: rand.New(rand.NewPCG(seed, 536))}).file()
		for _, kind := range allKinds {
			want, err := formatter.Buildtools.Format([]byte(src), "test", kind)
			if err != nil {
				t.Fatalf("%d, %s: %v\n%s", seed, kind, err, src)
			}
			got, err := checkIdempotent(t, formatter.CST, []byte(src), kind)
			if err != nil {
				t.Fatalf("%d, %s: %v\n%s", seed, kind, err, src)
			}
			wantLists := stringsInLists(t, want)
			srcLists, gotLists := stringsInLists(t, []byte(src)), stringsInLists(t, got)
			for i, list := range gotLists {
				if list != wantLists[i] && !leftAlone(srcLists[i], list, wantLists[i]) {
					t.Fatalf("%d, %s: source\n%s\nbuildtools\n%s\ncst\n%s", seed, kind, src, want, got)
				}
			}
			if !slices.Equal(srcLists, wantLists) {
				sorted[kind]++
			}
		}
	}
	for _, kind := range allKinds {
		if sorts := kind.IsBazel() || kind.IsBuck(); sorts != (sorted[kind] > 0) {
			t.Errorf("%s: %d files with a sorted list, want some: %v", kind, sorted[kind], sorts)
		}
	}
}
