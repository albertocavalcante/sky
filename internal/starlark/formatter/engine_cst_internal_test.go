package formatter

import (
	"errors"
	"hash/maphash"
	"maps"
	"strconv"
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// dedent removes the common leading tab indentation from a raw multi-line
// Starlark literal while preserving space indentation and any trailing newline.
func dedent(s string) string {
	s = strings.TrimPrefix(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && strings.Trim(lines[len(lines)-1], "\t") == "" {
		lines[len(lines)-1] = ""
	}

	minTabs := -1
	for _, line := range lines {
		if line == "" {
			continue
		}
		tabs := len(line) - len(strings.TrimLeft(line, "\t"))
		if minTabs == -1 || tabs < minTabs {
			minTabs = tabs
		}
	}
	if minTabs <= 0 {
		return strings.Join(lines, "\n")
	}

	prefix := strings.Repeat("\t", minTabs)
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, prefix)
	}
	return strings.Join(lines, "\n")
}

func verifyParsedCSTOutput(before, after, path string, kind filekind.Kind) error {
	beforeBytes := []byte(before)
	parsed := parser.ParseFile(beforeBytes)
	return verifyCSTOutput(parsed.Root().Green(), beforeBytes, []byte(after), path, kind)
}

func TestVerifyCSTOutput(t *testing.T) {
	cases := []struct {
		name   string
		before string
		after  string
		want   bool
	}{
		{
			name:   "sorted attribute list",
			before: "f(deps = ['b', 'a'])\n",
			after:  `f(deps = ["a", "b"])` + "\n",
			want:   true,
		},
		{
			name:   "sorted arguments",
			before: "f(1, b = 2, a = 1)\n",
			after:  "f(1, a = 1, b = 2)\n",
			want:   true,
		},
		{
			name: "layout",
			before: dedent(`
				x = [1,2]


				y=3
			`),
			after: dedent(`
				x = [
				    1,
				    2,
				]
				y = 3
			`),
			want: true,
		},
		{
			name: "moved comment",
			before: dedent(`
				x = 1  # a
				y = 2
			`),
			after: dedent(`
				x = 1

				# a
				y = 2
			`),
			want: true,
		},
		{
			name:   "syntax error",
			before: "x = [1]\n",
			after:  "x = [1\n",
			want:   false,
		},
		{
			name:   "lost comment",
			before: "x = 1  # a\n",
			after:  "x = 1\n",
			want:   false,
		},
		{
			name:   "repeated comment",
			before: "x = 1  # a\n",
			after: dedent(`
				x = 1  # a
				# a
			`),
			want: false,
		},
		{
			name:   "lost element",
			before: `f(deps = ["a", "b"])` + "\n",
			after:  `f(deps = ["a"])` + "\n",
			want:   false,
		},
		{
			name:   "changed string",
			before: `x = "a"` + "\n",
			after:  `x = "b"` + "\n",
			want:   false,
		},
		{
			name:   "string became a name",
			before: `x = "a"` + "\n",
			after:  "x = a\n",
			want:   false,
		},
		{
			name:   "reordered plain list",
			before: `x = ["b", "a"]` + "\n",
			after:  `x = ["a", "b"]` + "\n",
			want:   false,
		},
		{
			name:   "reordered mixed list",
			before: `f(deps = ["b", a])` + "\n",
			after:  `f(deps = [a, "b"])` + "\n",
			want:   false,
		},
		{
			name:   "reordered positional arguments",
			before: `f("b", "a")` + "\n",
			after:  `f("a", "b")` + "\n",
			want:   false,
		},
		{
			name:   "replaced use_repo extension",
			before: `use_repo(e, "a")` + "\n",
			after:  `use_repo("a", e)` + "\n",
			want:   false,
		},
		{
			name: "reordered statements",
			before: dedent(`
				x = 1
				y = 2
			`),
			after: dedent(`
				y = 2
				x = 1
			`),
			want: false,
		},
		{
			name: "load moved past a statement",
			before: dedent(`
				load("a", "a")
				x = 1
			`),
			after: dedent(`
				x = 1
				load("a", "a")
			`),
			want: false,
		},
		{
			name: "changed block",
			before: dedent(`
				if a:
				    b()
				    c()
			`),
			after: dedent(`
				if a:
				    b()
				c()
			`),
			want: false,
		},
		{
			name:   "tuple became a value",
			before: "x = (1,)\n",
			after:  "x = (1)\n",
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyParsedCSTOutput(tc.before, tc.after, "test.bzl", filekind.KindBUILD)
			if (err == nil) != tc.want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
				t.Fatalf("verifyCSTOutput = %v, want accepted = %v", err, tc.want)
			}
		})
	}
}

// Where nothing sorts arguments, a changed order is damage.
func TestVerifyCSTOutputKeepsOrder(t *testing.T) {
	cases := []struct {
		name   string
		before string
		after  string
	}{
		{
			name:   "arguments",
			before: "f(b = 2, a = 1)\n",
			after:  "f(a = 1, b = 2)\n",
		},
		{
			name:   "nested arguments",
			before: "x = [f(b = 2, a = 1)]\n",
			after:  "x = [f(a = 1, b = 2)]\n",
		},
		{
			name:   "list",
			before: `f(deps = ["b", "a"])` + "\n",
			after:  `f(deps = ["a", "b"])` + "\n",
		},
		{
			name:   "use_repo",
			before: `use_repo(e, "b", "a")` + "\n",
			after:  `use_repo(e, "a", "b")` + "\n",
		},
	}

	kinds := []struct {
		kind  filekind.Kind
		sorts bool
	}{
		{kind: filekind.KindBUILD, sorts: true},
		{kind: filekind.KindMODULE, sorts: true},
		{kind: filekind.KindWORKSPACE, sorts: true},
		{kind: filekind.KindBzl, sorts: false},
		{kind: filekind.KindBzlmod, sorts: false},
		{kind: filekind.KindBUCK, sorts: false},
		{kind: filekind.KindBzlBuck, sorts: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range kinds {
				err := verifyParsedCSTOutput(tc.before, tc.after, "test", k.kind)
				if (err == nil) != k.sorts {
					t.Errorf("%s, %s: got %v", tc.name, k.kind, err)
				}
			}
		})
	}

	src := dedent(`
		load("b", "d", "c")
		load("a", "a")
	`)
	sorted := dedent(`
		load("a", "a")
		load("b", "c", "d")
	`)
	if err := verifyParsedCSTOutput(src, sorted, "x.bzl", filekind.KindBzl); err != nil {
		t.Errorf("sorted loads: %v", err)
	}
}

// A repeated string may be missing only from a list that is sorted by the name of its
// argument of a call in a build file, including list operands and select values.
func TestVerifyCSTOutputRepeatedStrings(t *testing.T) {
	cases := []struct {
		name   string
		before string
		after  string
		want   bool
	}{
		{
			name:   "repeated",
			before: `f(deps = ["b", "a", "b"])` + "\n",
			after:  `f(deps = ["a", "b"])` + "\n",
			want:   true,
		},
		{
			name:   "other quotes",
			before: `f(srcs = ['a', "a"])` + "\n",
			after:  `f(srcs = ["a"])` + "\n",
			want:   true,
		},
		{
			name:   "escape",
			before: "f(data = [\"\\x61\", \"a\"])\n",
			after:  `f(data = ["a"])` + "\n",
			want:   true,
		},
		{
			name:   "three times",
			before: `f(deps = ["a", "a", "a"])` + "\n",
			after:  `f(deps = ["a"])` + "\n",
			want:   true,
		},
		{
			name:   "method",
			before: `f.g(deps = ["a", "a"])` + "\n",
			after:  `f.g(deps = ["a"])` + "\n",
			want:   true,
		},
		{
			name: "moved comment",
			before: dedent(`
				f(deps = [
				    "a",
				    "a",  # why
				])
			`),
			after: dedent(`
				f(deps = [
				    "a",  # why
				])
			`),
			want: true,
		},
		{
			name:   "parentheses",
			before: `f(deps = ["b", ("a"), "b", (("b"))])` + "\n",
			after:  `f(deps = [("a"), "b"])` + "\n",
			want:   true,
		},
		{
			name:   "other string in parentheses",
			before: `f(deps = ["b", ("a")])` + "\n",
			after:  `f(deps = ["b"])` + "\n",
			want:   false,
		},
		{
			name: "lost comment in parentheses",
			before: dedent(`
				f(deps = [
				    "a",
				    ("a"  # why
				    ),
				])
			`),
			after: dedent(`
				f(deps = [
				    "a",
				])
			`),
			want: false,
		},
		{
			name:   "tuple in the list",
			before: `f(deps = ["a", ("a",)])` + "\n",
			after:  `f(deps = ["a"])` + "\n",
			want:   false,
		},
		{
			name:   "sum in parentheses",
			before: `f(deps = ["a", ("a" + "b")])` + "\n",
			after:  `f(deps = ["a"])` + "\n",
			want:   false,
		},
		{
			name:   "copts in parentheses",
			before: `f(copts = ["b", ("a")])` + "\n",
			after:  `f(copts = [("a"), "b"])` + "\n",
			want:   false,
		},
		{
			name:   "not repeated",
			before: `f(deps = ["b", "a", "b"])` + "\n",
			after:  `f(deps = ["b"])` + "\n",
			want:   false,
		},
		{
			name:   "all of them",
			before: `f(deps = ["b", "a", "b"])` + "\n",
			after:  `f(deps = ["a"])` + "\n",
			want:   false,
		},
		{
			name:   "in another list",
			before: `f(deps = ["a"], srcs = ["a"])` + "\n",
			after:  `f(deps = ["a"], srcs = [])` + "\n",
			want:   false,
		},
		{
			name:   "bytes",
			before: `f(deps = ["a", b"a"])` + "\n",
			after:  `f(deps = ["a"])` + "\n",
			want:   false,
		},
		{
			name: "lost comment",
			before: dedent(`
				f(deps = [
				    "a",
				    "a",  # why
				])
			`),
			after: dedent(`
				f(deps = [
				    "a",
				])
			`),
			want: false,
		},
		{
			name:   "copts",
			before: `f(copts = ["a", "a"])` + "\n",
			after:  `f(copts = ["a"])` + "\n",
			want:   false,
		},
		{
			name:   "genrule.srcs",
			before: `genrule(srcs = ["a", "a"])` + "\n",
			after:  `genrule(srcs = ["a"])` + "\n",
			want:   false,
		},
		{
			name:   "mixed list",
			before: `f(deps = ["a", v, "a"])` + "\n",
			after:  `f(deps = ["a", v])` + "\n",
			want:   false,
		},
		{
			name:   "names",
			before: "f(deps = [v, v])\n",
			after:  "f(deps = [v])\n",
			want:   false,
		},
		{
			name:   "tuple",
			before: `f(deps = ("a", "a"))` + "\n",
			after:  `f(deps = ("a",))` + "\n",
			want:   false,
		},
		{
			name:   "list in a list",
			before: `f(deps = [["a", "a"]])` + "\n",
			after:  `f(deps = [["a"]])` + "\n",
			want:   false,
		},
		{
			name:   "list in a dict",
			before: `f(deps = {"k": ["a", "a"]})` + "\n",
			after:  `f(deps = {"k": ["a"]})` + "\n",
			want:   false,
		},
		{
			name:   "select value",
			before: `f(deps = select({"k": ["a", "a"]}))`,
			after:  `f(deps = select({"k": ["a"]}))`,
			want:   true,
		},
		{
			name:   "select nested sum",
			before: `f(deps = v + select({"k": v + ["a", "a"]}))`,
			after:  `f(deps = v + select({"k": v + ["a"]}))`,
			want:   true,
		},
		{
			name:   "select key",
			before: `f(deps = select({["a", "a"]: v}))`,
			after:  `f(deps = select({["a"]: v}))`,
			want:   false,
		},
		{
			name:   "select second arg",
			before: `f(deps = select(v, {"k": ["a", "a"]}))`,
			after:  `f(deps = select(v, {"k": ["a"]}))`,
			want:   false,
		},
		{
			name:   "other function",
			before: `f(deps = g({"k": ["a", "a"]}))`,
			after:  `f(deps = g({"k": ["a"]}))`,
			want:   false,
		},
		{
			name:   "other operator",
			before: `f(deps = ["a", "a"] * 2)`,
			after:  `f(deps = ["a"] * 2)`,
			want:   false,
		},
		{
			name:   "select flags",
			before: `f(copts = select({"k": ["a", "a"]}))`,
			after:  `f(copts = select({"k": ["a"]}))`,
			want:   false,
		},
		{
			name:   "select comprehension",
			before: `f(deps = select({k: ["a", "a"] for k in keys}))`,
			after:  `f(deps = select({k: ["a"] for k in keys}))`,
			want:   false,
		},
		{
			name:   "select lost item",
			before: `f(deps = select({"k": ["a", "b"]}))`,
			after:  `f(deps = select({"k": ["a"]}))`,
			want:   false,
		},
		{
			name:   "changed label",
			before: `f(deps = ["//pkg/y:y"])`,
			after:  `f(deps = ["//pkg/x"])`,
			want:   false,
		},
		{
			name:   "sum of lists",
			before: `f(deps = ["a", "a"] + v)` + "\n",
			after:  `f(deps = ["a"] + v)` + "\n",
			want:   true,
		},
		{
			name:   "positional argument",
			before: `f(["a", "a"])` + "\n",
			after:  `f(["a"])` + "\n",
			want:   false,
		},
		{
			name:   "variable",
			before: `deps = ["a", "a"]` + "\n",
			after:  `deps = ["a"]` + "\n",
			want:   false,
		},
		{
			name:   "call in an argument",
			before: `f(deps = g(deps = ["a", "a"]))` + "\n",
			after:  `f(deps = g(deps = ["a"]))` + "\n",
			want:   true,
		},
		{
			name:   "call in a list",
			before: `[f(deps = ["a", "a"]) for x in y]` + "\n",
			after:  `[f(deps = ["a"]) for x in y]` + "\n",
			want:   true,
		},
		{
			name:   "assigned call",
			before: `x = f(deps = ["a", "a"])` + "\n",
			after:  `x = f(deps = ["a"])` + "\n",
			want:   true,
		},
		{
			name:   "called result",
			before: `f(deps = ["a", "a"])()` + "\n",
			after:  `f(deps = ["a"])()` + "\n",
			want:   true,
		},
		{
			name: "call in a block",
			before: dedent(`
				if x:
				    f(deps = ["a", "a"])
			`),
			after: dedent(`
				if x:
				    f(deps = ["a"])
			`),
			want: true,
		},
	}

	kinds := []struct {
		kind  filekind.Kind
		sorts bool
	}{
		{kind: filekind.KindBUILD, sorts: true},
		{kind: filekind.KindMODULE, sorts: true},
		{kind: filekind.KindWORKSPACE, sorts: true},
		{kind: filekind.KindBzl, sorts: false},
		{kind: filekind.KindBzlmod, sorts: false},
		{kind: filekind.KindBUCK, sorts: false},
		{kind: filekind.KindBzlBuck, sorts: false},
		{kind: filekind.KindStarlark, sorts: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range kinds {
				err := verifyParsedCSTOutput(tc.before, tc.after, "test", k.kind)
				if (err == nil) != (tc.want && k.sorts) {
					t.Errorf("%s, %s: got %v", tc.name, k.kind, err)
				}
			}
		})
	}
}

// A list with "# keep sorted" is sorted in all files of Bazel and Buck2.
func TestVerifyCSTOutputKeepSorted(t *testing.T) {
	const mark = "  # keep sorted\n"

	cases := []struct {
		name   string
		before string
		after  string
		want   bool
	}{
		{
			name:   "order",
			before: `x = ["b", "a"]` + mark,
			after:  `x = ["a", "b"]` + mark,
			want:   true,
		},
		{
			name:   "repeated",
			before: `x = ["b", "a", 'b']` + mark,
			after:  `x = ["a", "b"]` + mark,
			want:   true,
		},
		{
			name:   "around another item",
			before: `x = ["b", "a", v, "d", "c"]` + mark,
			after:  `x = ["a", "b", v, "c", "d"]` + mark,
			want:   true,
		},
		{
			name:   "parentheses",
			before: `x = [("b"), "a"]` + mark,
			after:  `x = ["a", ("b")]` + mark,
			want:   true,
		},
		{
			name:   "past another item",
			before: `x = ["b", v, "a"]` + mark,
			after:  `x = ["a", v, "b"]` + mark,
			want:   false,
		},
		{
			name:   "repeated past another item",
			before: `x = ["b", v, "b"]` + mark,
			after:  `x = ["b", v]` + mark,
			want:   true,
		},
		{
			name:   "first of two past another item",
			before: `x = ["b", v, "b"]` + mark,
			after:  `x = [v, "b"]` + mark,
			want:   false,
		},
		{
			name:   "repeated other item",
			before: "x = [v, v]" + mark,
			after:  "x = [v]" + mark,
			want:   false,
		},
		{
			name:   "lost string",
			before: `x = ["b", "a"]` + mark,
			after:  `x = ["a"]` + mark,
			want:   false,
		},
		{
			name:   "other items",
			before: "x = [w, v]" + mark,
			after:  "x = [v, w]" + mark,
			want:   false,
		},
		{
			name:   "tuple",
			before: `x = ("b", "a")` + mark,
			after:  `x = ("a", "b")` + mark,
			want:   false,
		},
		{
			name:   "arguments",
			before: `f("b", "a")` + mark,
			after:  `f("a", "b")` + mark,
			want:   false,
		},
		{
			name:   "lost comment",
			before: `x = ["b", "a"]` + mark,
			after:  `x = ["a", "b"]` + "\n",
			want:   false,
		},
		{
			name: "lost comment in front of parentheses",
			before: dedent(`
				# keep sorted
				x = [
				    # why
				    ("a"),
				]
			`),
			after: dedent(`
				# keep sorted
				x = [
				    ("a"),
				]
			`),
			want: false,
		},
		{
			name: "lost comment in parentheses",
			before: dedent(`
				# keep sorted
				x = [
				    ("a"  # why
				    ),
				]
			`),
			after: dedent(`
				# keep sorted
				x = [
				    ("a"),
				]
			`),
			want: false,
		},
		{
			name: "lost comment in nested parentheses",
			before: dedent(`
				# keep sorted
				x = [
				    (("a")  # why
				    ),
				]
			`),
			after: dedent(`
				# keep sorted
				x = [
				    (("a")),
				]
			`),
			want: false,
		},
		{
			name: "lost comment of a repeated string in parentheses",
			before: dedent(`
				# keep sorted
				x = [
				    "a",
				    # why
				    ("a"),
				]
			`),
			after: dedent(`
				# keep sorted
				x = [
				    "a",
				]
			`),
			want: false,
		},
		{
			name: "lost comment of a comma",
			before: dedent(`
				# keep sorted
				x = [
				    "a",
				    "a"
				    # why
				    ,
				]
			`),
			after: dedent(`
				# keep sorted
				x = [
				    "a",
				]
			`),
			want: false,
		},
		{
			name: "comment moves to parentheses",
			before: dedent(`
				# keep sorted
				x = [
				    "c",  # why
				    "a",
				    ("d"),
				]
			`),
			after: dedent(`
				# keep sorted
				x = [
				    "a",
				    "c",  # why
				    ("d"),
				]
			`),
			want: true,
		},
	}

	kinds := []struct {
		kind  filekind.Kind
		sorts bool
	}{
		{kind: filekind.KindBUILD, sorts: true},
		{kind: filekind.KindBzl, sorts: true},
		{kind: filekind.KindBUCK, sorts: true},
		{kind: filekind.KindScl, sorts: true},
		{kind: filekind.KindStarlark, sorts: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range kinds {
				err := verifyParsedCSTOutput(tc.before, tc.after, "test", k.kind)
				if (err == nil) != (tc.want && k.sorts) {
					t.Errorf("%s, %s: got %v", tc.name, k.kind, err)
				}
			}
		})
	}
}

// "# keep sorted" counts only for the statement of the file that has it.
func TestVerifyCSTOutputKeepSortedElsewhere(t *testing.T) {
	const (
		list   = `x = ["b", "a", "b"]`
		sorted = `x = ["a", "b"]`
	)

	cases := []struct {
		name   string
		before string // before the list
		after  string // after the list
		want   bool
	}{
		{
			name:   "above",
			before: "# keep sorted\n",
			after:  "\n",
			want:   true,
		},
		{
			name: "above, with a line between",
			before: dedent(`
				# keep sorted
				# why
			`),
			after: "\n",
			want:  true,
		},
		{
			name:   "other case",
			before: "# Keep Sorted: why\n",
			after:  "\n",
			want:   true,
		},
		{
			name:   "behind",
			before: "",
			after:  "  # keep sorted\n",
			want:   true,
		},
		{
			name:   "behind, at the end",
			before: "",
			after:  "  # keep sorted",
			want:   true,
		},
		{
			name:   "behind, before a statement",
			before: "",
			after:  "  # keep sorted\ny = 1\n",
			want:   true,
		},
		{
			name:   "below",
			before: "",
			after: "\n" + dedent(`
				# keep sorted

				y = 1
			`),
			want: true,
		},
		{
			name:   "below, before a load",
			before: "",
			after: "\n" + dedent(`
				# keep sorted

				load("c", "c")
			`),
			want: true,
		},
		{
			name:   "below, at the end",
			before: "",
			after:  "\n# keep sorted\n",
			want:   true,
		},
		{
			name: "after a load",
			before: dedent(`
				load("c", "c")
				# keep sorted
			`),
			after: "\n",
			want:  true,
		},
		{
			name: "after two statements on a line",
			before: dedent(`
				y = 1; z = 2
				# keep sorted
			`),
			after: "\n",
			want:  true,
		},
		{
			name:   "in a def",
			before: "def f():\n    # keep sorted\n    ",
			after:  "\n    return x\n",
			want:   true,
		},
		{
			name:   "in the statement above",
			before: "y = [1]  # keep sorted\n",
			after:  "\n",
			want:   false,
		},
		{
			name:   "behind a load above",
			before: `load("c", "c")  # keep sorted` + "\n",
			after:  "\n",
			want:   false,
		},
		{
			name: "above the statement above",
			before: dedent(`
				# keep sorted
				y = 1
			`),
			after: "\n",
			want:  false,
		},
		{
			name:   "in the statement below",
			before: "",
			after: "\n" + dedent(`
				y = [
				    1,  # keep sorted
				]
			`),
			want: false,
		},
		{
			name:   "behind the statement below",
			before: "",
			after:  "\ny = 1  # keep sorted\n",
			want:   false,
		},
		{
			name: "above a load",
			before: dedent(`
				# keep sorted
				load("c", "c")
			`),
			after: "\n",
			want:  false,
		},
		{
			name:   "in a load below",
			before: "",
			after: "\n" + dedent(`
				load(
				    "c",
				    "c",  # keep sorted
				)
			`),
			want: false,
		},
		{
			name:   "below a load below",
			before: "",
			after: "\n" + dedent(`
				load("c", "c")
				# keep sorted
				y = 1
			`),
			want: false,
		},
		{
			name:   "in a string",
			before: `y = "# keep sorted"` + "\n",
			after:  "\n",
			want:   false,
		},
		{
			name:   "in a string of the statement",
			before: "",
			after:  ` + ["# keep sorted", v]` + "\n",
			want:   false,
		},
	}

	kinds := []filekind.Kind{
		filekind.KindBUILD,
		filekind.KindBzl,
		filekind.KindBUCK,
		filekind.KindScl,
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.before + list + tc.after
			out := tc.before + sorted + tc.after
			for _, kind := range kinds {
				err := verifyParsedCSTOutput(src, out, "test", kind)
				if (err == nil) != tc.want {
					t.Errorf("%s, %s: got %v", tc.name, kind, err)
				}
			}
		})
	}

	// Loads can change places. The statements around them do not.
	src := dedent(`
		load("b", "b")
		load("a", "a")
		y = 1
		# keep sorted
		x = ["b", "a"]
	`)
	want := dedent(`
		load("a", "a")
		load("b", "b")
		y = 1
		# keep sorted
		x = ["a", "b"]
	`)
	if err := verifyParsedCSTOutput(src, want, "x.bzl", filekind.KindBzl); err != nil {
		t.Errorf("sorted loads: %v", err)
	}
}

// "# keep sorted" applies only to the specific list it marks, not sibling lists
// in the same call, dict, or function body (#687).
func TestVerifyCSTOutputKeepSortedScopedToMarkedList(t *testing.T) {
	cases := []struct {
		name   string
		before string
		after  string
		want   bool
	}{
		{
			name: "sibling call argument not marked",
			before: dedent(`
				f(
				    # keep sorted
				    srcs = ["b", "a"],
				    copts = ["a", "a"],
				)
			`),
			after: dedent(`
				f(
				    # keep sorted
				    srcs = ["a", "b"],
				    copts = ["a"],
				)
			`),
			want: false,
		},
		{
			name: "marked call argument sorted while sibling unchanged",
			before: dedent(`
				f(
				    # keep sorted
				    other = ["b", "a", "b"],
				    copts = ["a", "a"],
				)
			`),
			after: dedent(`
				f(
				    # keep sorted
				    other = ["a", "b"],
				    copts = ["a", "a"],
				)
			`),
			want: true,
		},
		{
			name: "other list in same def not marked",
			before: dedent(`
				def g():
				    # keep sorted
				    a = ["b", "a"]
				    b = ["a", "a"]
				    return a, b
			`),
			after: dedent(`
				def g():
				    # keep sorted
				    a = ["a", "b"]
				    b = ["a"]
				    return a, b
			`),
			want: false,
		},
		{
			name: "keep sorted above def does not mark lists inside body",
			before: dedent(`
				# keep sorted
				def g():
				    b = ["a", "a"]
				    return b
			`),
			after: dedent(`
				# keep sorted
				def g():
				    b = ["a"]
				    return b
			`),
			want: false,
		},
		{
			name: "sibling dict entry not marked",
			before: dedent(`
				x = {
				    # keep sorted
				    "k": ["b", "a"],
				    "m": ["a", "a"],
				}
			`),
			after: dedent(`
				x = {
				    # keep sorted
				    "k": ["a", "b"],
				    "m": ["a"],
				}
			`),
			want: false,
		},
		{
			name: "inner list inside marked list not dropped",
			before: dedent(`
				x = [
				    # keep sorted
				    "b",
				    "a",
				    ["c", "c"],
				]
			`),
			after: dedent(`
				x = [
				    # keep sorted
				    "a",
				    "b",
				    ["c"],
				]
			`),
			want: false,
		},
	}

	kinds := []filekind.Kind{
		filekind.KindBUILD,
		filekind.KindBzl,
		filekind.KindBUCK,
		filekind.KindScl,
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range kinds {
				err := verifyParsedCSTOutput(tc.before, tc.after, "test", kind)
				if (err == nil) != tc.want {
					t.Errorf("%s (%s): got err=%v, want accepted=%v", tc.name, kind, err, tc.want)
				}
			}
		})
	}
}

// The engine must refuse the output of a faulty pipeline instead of returning
// a damaged file. Both outputs join code to a line comment.
func TestCSTRefusesDamagedOutput(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		faulty string
	}{
		{
			name: "element inside comment",
			src: dedent(`
				cc_library(name = "a", deps = ["//z:z", ":b"  # why
				])
			`),
			faulty: dedent(`
				cc_library(name = "a", deps = [":b",  # why "//z:z"
				])
			`),
		},
		{
			name: "bracket inside comment",
			src: dedent(`
				x(srcs = [
				    "b",  # why
				    "a"])
			`),
			faulty: dedent(`
				x(srcs = [
				    "a",
				    "b"  # why])
			`),
		},
	}

	kinds := []filekind.Kind{
		filekind.KindBUILD,
		filekind.KindBUCK,
		filekind.KindStarlark,
	}

	for _, tc := range cases {
		for _, kind := range kinds {
			t.Run(tc.name+"/"+string(kind), func(t *testing.T) {
				var tree *syntax.Tree
				faulty := func(parser.Tree, []byte, filekind.Kind) ([]byte, *syntax.Tree, error) {
					return []byte(tc.faulty), tree, nil
				}

				// The tree of the source must not hide what is in the result.
				for _, text := range []string{"", tc.src, tc.faulty} {
					if text != "" {
						parsed := parser.ParseFile([]byte(text))
						tree = parsed.SyntaxTree()
					}
					out, err := cstEngine{}.formatVerified([]byte(tc.src), "test", kind, faulty)
					if out != nil || !errors.Is(err, ErrInvalidFormattedOutput) {
						t.Fatalf("expected a refusal, got %q (%v)", out, err)
					}
				}
			})
		}
	}
}

// verifyFStrings reads the f-strings apart from the CST parser.
func TestVerifyFStrings(t *testing.T) {
	const src = "x = f'a {b}'  # c\n"

	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "unchanged",
			out:  src,
			want: true,
		},
		{
			name: "moved comment and spacing",
			out: dedent(`
				x  =  f'a {b}'
				# c
			`),
			want: true,
		},
		{
			name: "changed expression spacing",
			out:  "x = f'a  {b}'  # c\n",
			want: false,
		},
		{
			name: "changed quotes",
			out:  `x = f"a {b}"  # c` + "\n",
			want: false,
		},
		{
			name: "dropped f prefix",
			out:  "x = 'a {b}'  # c\n",
			want: false,
		},
		{
			name: "changed target name",
			out:  "y = f'a {b}'  # c\n",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyFStrings([]byte(src), []byte(tc.out), "x.bzl", filekind.KindBzlBuck)
			if (err == nil) != tc.want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
				t.Errorf("%q: %v", tc.out, err)
			}
		})
	}
}

// Only the indentation of a docstring can change, and no other string.
func TestVerifyCSTOutputDocstring(t *testing.T) {
	const doc = "\"\"\"a\n" +
		"\n" +
		"  b \n" +
		"    c\n" +
		"  \"\"\"\n"
	moved := dedent(`
		"""a

		    b
		      c
		    """
	`)

	cases := []struct {
		name   string
		before string
		after  string
		want   bool
	}{
		{
			name:   "docstring",
			before: "def f():\n  " + doc,
			after:  "def f():\n    " + moved,
			want:   true,
		},
		{
			name:   "raw",
			before: "def f():\n  r" + doc,
			after:  "def f():\n    r" + moved,
			want:   true,
		},
		{
			name:   "in a function in a block",
			before: "if x:\n  def f():\n    " + doc + "    y\n",
			after:  "if x:\n  def f():\n    " + moved + "    y\n",
			want:   true,
		},
		{
			name:   "one line",
			before: "def f(): " + doc,
			after:  "def f():\n    " + moved,
			want:   true,
		},
		{
			name: "semicolon",
			before: dedent(`
				def f():
				  a;b
			`),
			after: dedent(`
				def f():
				  a
				  b
			`),
			want: true,
		},
		{
			name: "spaces at line ends",
			before: "def f():\n" +
				"  \"\"\"a\n" +
				"  b  \n" +
				"   \n" +
				"  c\"\"\"\n",
			after: dedent(`
				def f():
				    """a
				    b

				    c"""
			`),
			want: true,
		},
		{
			name: "spaces at line ends of Windows",
			before: "def f():\n" +
				"  \"\"\"a\r\n" +
				"  b  \r\n" +
				"  c\"\"\"\n",
			after: "def f():\n" +
				"    \"\"\"a\r\n" +
				"    b\r\n" +
				"    c\"\"\"\n",
			want: true,
		},
		{
			name: "few spaces before the last quotes",
			before: dedent(`
				def f():
				    """a
				    b
				  """
			`),
			after: dedent(`
				def f():
				  """a
				  b
				"""
			`),
			want: true,
		},
		{
			name: "tab at a line end",
			before: "def f():\n" +
				"  \"\"\"a\n" +
				"  b\t\n" +
				"  \"\"\"\n",
			after: dedent(`
				def f():
				  """a
				  b
				  """
			`),
			want: false,
		},
		{
			name: "tab on an empty line",
			before: "def f():\n" +
				"  \"\"\"a\n" +
				"\t\n" +
				"  b\"\"\"\n",
			after: dedent(`
				def f():
				  """a

				  b"""
			`),
			want: false,
		},
		{
			name: "space behind a backslash",
			before: "def f():\n" +
				"  \"\"\"a\n" +
				"  b\\ \n" +
				"  c\"\"\"\n",
			after: "def f():\n" +
				"  \"\"\"a\n" +
				"  b\\\n" +
				"  c\"\"\"\n",
			want: false,
		},
		{
			name: "space behind the first line",
			before: "def f():\n" +
				"  \"\"\"a \n" +
				"  b\"\"\"\n",
			after: dedent(`
				def f():
				  """a
				  b"""
			`),
			want: false,
		},
		{
			name: "space before the last quotes",
			before: dedent(`
				def f():
				  """a
				  b """
			`),
			after: dedent(`
				def f():
				  """a
				  b"""
			`),
			want: false,
		},
		{
			name:   "text",
			before: "def f():\n  " + doc,
			after: dedent(`
				def f():
				    """a

				    b
				      d
				    """
			`),
			want: false,
		},
		{
			name:   "indentation of one line",
			before: "def f():\n  " + doc,
			after: dedent(`
				def f():
				    """a

				    b
				        c
				    """
			`),
			want: false,
		},
		{
			name:   "first line",
			before: "def f():\n  " + doc,
			after: dedent(`
				def f():
				    """ a

				    b
				      c
				    """
			`),
			want: false,
		},
		{
			name:   "one quote",
			before: "def f():\n  'a\\\n  b'\n",
			after:  "def f():\n    'a\\\n    b'\n",
			want:   false,
		},
		{
			name:   "second string",
			before: "def f():\n  1\n  " + doc,
			after:  "def f():\n    1\n    " + moved,
			want:   false,
		},
		{
			name:   "string of a file",
			before: doc,
			after:  moved,
			want:   false,
		},
		{
			name:   "string of a block",
			before: "if x:\n  " + doc,
			after:  "if x:\n    " + moved,
			want:   false,
		},
		{
			name:   "value",
			before: "def f():\n  x = " + doc,
			after:  "def f():\n    x = " + moved,
			want:   false,
		},
		{
			name:   "part of an expression",
			before: "def f():\n  " + doc[:len(doc)-1] + ".x\n",
			after:  "def f():\n    " + moved[:len(moved)-1] + ".x\n",
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyParsedCSTOutput(tc.before, tc.after, "test", filekind.KindStarlark)
			if (err == nil) != tc.want {
				t.Errorf("%s: got %v", tc.name, err)
			}
		})
	}
}

// The parser has no comments behind a token, and no names in front of the module of a load.
// The hash must see both in case that changes.
func TestProgramHasherBuiltTrees(t *testing.T) {
	seed := maphash.MakeSeed()

	hash := func(children ...syntax.GreenElement) (uint64, map[string]int) {
		t.Helper()
		h := programHasher{
			seed:     seed,
			comments: map[string]int{},
			stack:    new([]uint64),
		}
		sum := h.node(syntax.NewGreenNode(syntax.KindLoadStmt, children), elsewhere)
		if len(*h.stack) != 0 {
			t.Errorf("%d hashes are left on the stack", len(*h.stack))
		}
		return sum, h.comments
	}

	token := func(text string, trailing ...syntax.Trivia) syntax.GreenElement {
		return syntax.TokenElement(syntax.NewToken(syntax.KindIdentifier, text, nil, trailing))
	}

	binding := func(name string) syntax.GreenElement {
		node := syntax.NewGreenNode(syntax.KindLoadBinding, []syntax.GreenElement{token(name)})
		return syntax.NodeElement(node)
	}

	_, comments := hash(token("a", syntax.NewTrivia(syntax.TriviaComment, "# c ")))
	if !maps.Equal(comments, map[string]int{"# c": 1}) {
		t.Errorf("comment behind a token: got %v", comments)
	}

	// The order of the hashes is random, so one name can be right by chance.
	for i := range 20 {
		name := strconv.Itoa(i)
		before, _ := hash(token("m"), binding(name))
		after, _ := hash(binding(name), token("m"))
		if before == after {
			t.Errorf("name %s can move to the front of the module", name)
		}
	}

	ab, _ := hash(token("m"), binding("a"), binding("b"))
	ba, _ := hash(token("m"), binding("b"), binding("a"))
	if ab != ba {
		t.Error("names cannot change places")
	}
}

// Each node and context is fingerprinted at most once even when every call
// argument contains another call. The number of contexts is fixed.
func TestArgumentFingerprintsMemoizeNestedCalls(t *testing.T) {
	const depth = 200
	src := "x = " + strings.Repeat("f(", depth) + "0" + strings.Repeat(", 1)", depth) + "\n"
	tree := parser.ParseFile([]byte(src))
	root := tree.Root().Green()

	memo := map[argumentMemoKey]uint64{}
	h := programHasher{
		seed:          maphash.MakeSeed(),
		argumentOrder: true,
		argumentMemo:  memo,
		comments:      map[string]int{},
		stack:         new([]uint64),
	}

	var nodes []*syntax.GreenNode
	var visit func(*syntax.GreenNode)
	visit = func(n *syntax.GreenNode) {
		nodes = append(nodes, n)
		for child := range n.Children() {
			if childNode, ok := child.Node(); ok {
				visit(childNode)
			}
		}
	}
	visit(root)

	for _, n := range nodes {
		h.node(n, elsewhere)
	}
	if len(memo) > len(nodes)*int(sortedArgument+1) {
		t.Fatalf("memo has %d entries for %d syntax nodes", len(memo), len(nodes))
	}

	count := len(memo)
	for _, n := range nodes {
		h.node(n, elsewhere)
	}
	if len(memo) != count {
		t.Fatalf("repeated fingerprints added %d entries", len(memo)-count)
	}
}
