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

func TestVerifyCSTOutput(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"sorted attribute list", "f(deps = ['b', 'a'])\n", "f(deps = [\"a\", \"b\"])\n", true},
		{"sorted arguments", "f(1, b = 2, a = 1)\n", "f(1, a = 1, b = 2)\n", true},
		{"layout", "x = [1,2]\n\n\ny=3\n", "x = [\n    1,\n    2,\n]\ny = 3\n", true},
		{"moved comment", "x = 1  # a\ny = 2\n", "x = 1\n\n# a\ny = 2\n", true},

		{"syntax error", "x = [1]\n", "x = [1\n", false},
		{"lost comment", "x = 1  # a\n", "x = 1\n", false},
		{"repeated comment", "x = 1  # a\n", "x = 1  # a\n# a\n", false},
		{"lost element", "f(deps = [\"a\", \"b\"])\n", "f(deps = [\"a\"])\n", false},
		{"changed string", "x = \"a\"\n", "x = \"b\"\n", false},
		{"string became a name", "x = \"a\"\n", "x = a\n", false},
		{"reordered plain list", "x = [\"b\", \"a\"]\n", "x = [\"a\", \"b\"]\n", false},
		{"reordered mixed list", "f(deps = [\"b\", a])\n", "f(deps = [a, \"b\"])\n", false},
		{"reordered positional arguments", "f(\"b\", \"a\")\n", "f(\"a\", \"b\")\n", false},
		{"replaced use_repo extension", "use_repo(e, \"a\")\n", "use_repo(\"a\", e)\n", false},
		{"reordered statements", "x = 1\ny = 2\n", "y = 2\nx = 1\n", false},
		{"load moved past a statement", "load(\"a\", \"a\")\nx = 1\n", "x = 1\nload(\"a\", \"a\")\n", false},
		{"changed block", "if a:\n    b()\n    c()\n", "if a:\n    b()\nc()\n", false},
		{"tuple became a value", "x = (1,)\n", "x = (1)\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := parser.ParseFile([]byte(tc.before))
			err := verifyCSTOutput(before.Root().Green(), []byte(tc.before), []byte(tc.after), "test.bzl", filekind.KindBUILD)
			if (err == nil) != tc.want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
				t.Fatalf("verifyCSTOutput = %v, want accepted = %v", err, tc.want)
			}
		})
	}
}

// Where nothing sorts arguments, a changed order is damage.
func TestVerifyCSTOutputKeepsOrder(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{"arguments", "f(b = 2, a = 1)\n", "f(a = 1, b = 2)\n"},
		{"nested arguments", "x = [f(b = 2, a = 1)]\n", "x = [f(a = 1, b = 2)]\n"},
		{"list", "f(deps = [\"b\", \"a\"])\n", "f(deps = [\"a\", \"b\"])\n"},
		{"use_repo", "use_repo(e, \"b\", \"a\")\n", "use_repo(e, \"a\", \"b\")\n"},
	} {
		for _, k := range []struct {
			kind  filekind.Kind
			sorts bool
		}{
			{filekind.KindBUILD, true}, {filekind.KindMODULE, true}, {filekind.KindWORKSPACE, true},
			{filekind.KindBzl, false}, {filekind.KindBzlmod, false}, {filekind.KindBUCK, false}, {filekind.KindBzlBuck, false},
		} {
			before := parser.ParseFile([]byte(tc.before))
			err := verifyCSTOutput(before.Root().Green(), []byte(tc.before), []byte(tc.after), "test", k.kind)
			if (err == nil) != k.sorts {
				t.Errorf("%s, %s: got %v", tc.name, k.kind, err)
			}
		}
	}
	const src, sorted = "load(\"b\", \"d\", \"c\")\nload(\"a\", \"a\")\n", "load(\"a\", \"a\")\nload(\"b\", \"c\", \"d\")\n"
	parsed := parser.ParseFile([]byte(src))
	if err := verifyCSTOutput(parsed.Root().Green(), []byte(src), []byte(sorted), "x.bzl", filekind.KindBzl); err != nil {
		t.Errorf("sorted loads: %v", err)
	}
}

// A repeated string may be missing only from a list that is sorted by the name of its
// argument of a call in a build file, including list operands and select values.
func TestVerifyCSTOutputRepeatedStrings(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"repeated", "f(deps = [\"b\", \"a\", \"b\"])\n", "f(deps = [\"a\", \"b\"])\n", true},
		{"other quotes", "f(srcs = ['a', \"a\"])\n", "f(srcs = [\"a\"])\n", true},
		{"escape", "f(data = [\"\\x61\", \"a\"])\n", "f(data = [\"a\"])\n", true},
		{"three times", "f(deps = [\"a\", \"a\", \"a\"])\n", "f(deps = [\"a\"])\n", true},
		{"method", "f.g(deps = [\"a\", \"a\"])\n", "f.g(deps = [\"a\"])\n", true},
		{"moved comment", "f(deps = [\n    \"a\",\n    \"a\",  # why\n])\n", "f(deps = [\n    \"a\",  # why\n])\n", true},
		{"parentheses", "f(deps = [\"b\", (\"a\"), \"b\", ((\"b\"))])\n", "f(deps = [(\"a\"), \"b\"])\n", true},

		{"other string in parentheses", "f(deps = [\"b\", (\"a\")])\n", "f(deps = [\"b\"])\n", false},
		{"lost comment in parentheses", "f(deps = [\n    \"a\",\n    (\"a\"  # why\n    ),\n])\n", "f(deps = [\n    \"a\",\n])\n", false},
		{"tuple in the list", "f(deps = [\"a\", (\"a\",)])\n", "f(deps = [\"a\"])\n", false},
		{"sum in parentheses", "f(deps = [\"a\", (\"a\" + \"b\")])\n", "f(deps = [\"a\"])\n", false},
		{"copts in parentheses", "f(copts = [\"b\", (\"a\")])\n", "f(copts = [(\"a\"), \"b\"])\n", false},
		{"not repeated", "f(deps = [\"b\", \"a\", \"b\"])\n", "f(deps = [\"b\"])\n", false},
		{"all of them", "f(deps = [\"b\", \"a\", \"b\"])\n", "f(deps = [\"a\"])\n", false},
		{"in another list", "f(deps = [\"a\"], srcs = [\"a\"])\n", "f(deps = [\"a\"], srcs = [])\n", false},
		{"bytes", "f(deps = [\"a\", b\"a\"])\n", "f(deps = [\"a\"])\n", false},
		{"lost comment", "f(deps = [\n    \"a\",\n    \"a\",  # why\n])\n", "f(deps = [\n    \"a\",\n])\n", false},
		{"copts", "f(copts = [\"a\", \"a\"])\n", "f(copts = [\"a\"])\n", false},
		{"genrule.srcs", "genrule(srcs = [\"a\", \"a\"])\n", "genrule(srcs = [\"a\"])\n", false},
		{"mixed list", "f(deps = [\"a\", v, \"a\"])\n", "f(deps = [\"a\", v])\n", false},
		{"names", "f(deps = [v, v])\n", "f(deps = [v])\n", false},
		{"tuple", "f(deps = (\"a\", \"a\"))\n", "f(deps = (\"a\",))\n", false},
		{"list in a list", "f(deps = [[\"a\", \"a\"]])\n", "f(deps = [[\"a\"]])\n", false},
		{"list in a dict", "f(deps = {\"k\": [\"a\", \"a\"]})\n", "f(deps = {\"k\": [\"a\"]})\n", false},
		{"select value", `f(deps = select({"k": ["a", "a"]}))`, `f(deps = select({"k": ["a"]}))`, true},
		{"select nested sum", `f(deps = v + select({"k": v + ["a", "a"]}))`, `f(deps = v + select({"k": v + ["a"]}))`, true},
		{"select key", `f(deps = select({["a", "a"]: v}))`, `f(deps = select({["a"]: v}))`, false},
		{"select second arg", `f(deps = select(v, {"k": ["a", "a"]}))`, `f(deps = select(v, {"k": ["a"]}))`, false},
		{"other function", `f(deps = g({"k": ["a", "a"]}))`, `f(deps = g({"k": ["a"]}))`, false},
		{"other operator", `f(deps = ["a", "a"] * 2)`, `f(deps = ["a"] * 2)`, false},
		{"select flags", `f(copts = select({"k": ["a", "a"]}))`, `f(copts = select({"k": ["a"]}))`, false},
		{"select comprehension", `f(deps = select({k: ["a", "a"] for k in keys}))`, `f(deps = select({k: ["a"] for k in keys}))`, false},
		{"select lost item", `f(deps = select({"k": ["a", "b"]}))`, `f(deps = select({"k": ["a"]}))`, false},
		{"changed label", `f(deps = ["//pkg/y:y"])`, `f(deps = ["//pkg/x"])`, false},
		{"sum of lists", "f(deps = [\"a\", \"a\"] + v)\n", "f(deps = [\"a\"] + v)\n", true},
		{"positional argument", "f([\"a\", \"a\"])\n", "f([\"a\"])\n", false},
		{"variable", "deps = [\"a\", \"a\"]\n", "deps = [\"a\"]\n", false},
		{"call in an argument", "f(deps = g(deps = [\"a\", \"a\"]))\n", "f(deps = g(deps = [\"a\"]))\n", true},
		{"call in a list", "[f(deps = [\"a\", \"a\"]) for x in y]\n", "[f(deps = [\"a\"]) for x in y]\n", true},
		{"assigned call", "x = f(deps = [\"a\", \"a\"])\n", "x = f(deps = [\"a\"])\n", true},
		{"called result", "f(deps = [\"a\", \"a\"])()\n", "f(deps = [\"a\"])()\n", true},
		{"call in a block", "if x:\n    f(deps = [\"a\", \"a\"])\n", "if x:\n    f(deps = [\"a\"])\n", true},
	} {
		for kind, sorts := range map[filekind.Kind]bool{
			filekind.KindBUILD: true, filekind.KindMODULE: true, filekind.KindWORKSPACE: true,
			filekind.KindBzl: false, filekind.KindBzlmod: false, filekind.KindBUCK: false, filekind.KindBzlBuck: false,
			filekind.KindStarlark: false,
		} {
			before := parser.ParseFile([]byte(tc.before))
			err := verifyCSTOutput(before.Root().Green(), []byte(tc.before), []byte(tc.after), "test", kind)
			if (err == nil) != (tc.want && sorts) {
				t.Errorf("%s, %s: got %v", tc.name, kind, err)
			}
		}
	}
}

// A list with "# keep sorted" is sorted in all files of Bazel and Buck2.
func TestVerifyCSTOutputKeepSorted(t *testing.T) {
	const mark = "  # keep sorted\n"
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"order", "x = [\"b\", \"a\"]" + mark, "x = [\"a\", \"b\"]" + mark, true},
		{"repeated", "x = [\"b\", \"a\", 'b']" + mark, "x = [\"a\", \"b\"]" + mark, true},
		{"around another item", "x = [\"b\", \"a\", v, \"d\", \"c\"]" + mark, "x = [\"a\", \"b\", v, \"c\", \"d\"]" + mark, true},
		{"parentheses", "x = [(\"b\"), \"a\"]" + mark, "x = [\"a\", (\"b\")]" + mark, true},
		{"past another item", "x = [\"b\", v, \"a\"]" + mark, "x = [\"a\", v, \"b\"]" + mark, false},
		{"repeated past another item", "x = [\"b\", v, \"b\"]" + mark, "x = [\"b\", v]" + mark, true},
		{"first of two past another item", "x = [\"b\", v, \"b\"]" + mark, "x = [v, \"b\"]" + mark, false},
		{"repeated other item", "x = [v, v]" + mark, "x = [v]" + mark, false},
		{"lost string", "x = [\"b\", \"a\"]" + mark, "x = [\"a\"]" + mark, false},
		{"other items", "x = [w, v]" + mark, "x = [v, w]" + mark, false},
		{"tuple", "x = (\"b\", \"a\")" + mark, "x = (\"a\", \"b\")" + mark, false},
		{"arguments", "f(\"b\", \"a\")" + mark, "f(\"a\", \"b\")" + mark, false},
		{"lost comment", "x = [\"b\", \"a\"]" + mark, "x = [\"a\", \"b\"]\n", false},
		{"lost comment in front of parentheses", "# keep sorted\nx = [\n    # why\n    (\"a\"),\n]\n", "# keep sorted\nx = [\n    (\"a\"),\n]\n", false},
		{"lost comment in parentheses", "# keep sorted\nx = [\n    (\"a\"  # why\n    ),\n]\n", "# keep sorted\nx = [\n    (\"a\"),\n]\n", false},
		{"lost comment in nested parentheses", "# keep sorted\nx = [\n    ((\"a\")  # why\n    ),\n]\n", "# keep sorted\nx = [\n    ((\"a\")),\n]\n", false},
		{"lost comment of a repeated string in parentheses", "# keep sorted\nx = [\n    \"a\",\n    # why\n    (\"a\"),\n]\n", "# keep sorted\nx = [\n    \"a\",\n]\n", false},
		{"lost comment of a comma", "# keep sorted\nx = [\n    \"a\",\n    \"a\"\n    # why\n    ,\n]\n", "# keep sorted\nx = [\n    \"a\",\n]\n", false},
		{"comment moves to parentheses", "# keep sorted\nx = [\n    \"c\",  # why\n    \"a\",\n    (\"d\"),\n]\n", "# keep sorted\nx = [\n    \"a\",\n    \"c\",  # why\n    (\"d\"),\n]\n", true},
	} {
		for kind, sorts := range map[filekind.Kind]bool{
			filekind.KindBUILD: true, filekind.KindBzl: true, filekind.KindBUCK: true, filekind.KindScl: true,
			filekind.KindStarlark: false,
		} {
			before := parser.ParseFile([]byte(tc.before))
			err := verifyCSTOutput(before.Root().Green(), []byte(tc.before), []byte(tc.after), "test", kind)
			if (err == nil) != (tc.want && sorts) {
				t.Errorf("%s, %s: got %v", tc.name, kind, err)
			}
		}
	}
}

// "# keep sorted" counts only for the statement of the file that has it.
func TestVerifyCSTOutputKeepSortedElsewhere(t *testing.T) {
	const list, sorted = "x = [\"b\", \"a\", \"b\"]", "x = [\"a\", \"b\"]"
	for _, tc := range []struct {
		name, before, after string // around the list
		want                bool
	}{
		{"above", "# keep sorted\n", "\n", true},
		{"above, with a line between", "# keep sorted\n# why\n", "\n", true},
		{"other case", "# Keep Sorted: why\n", "\n", true},
		{"behind", "", "  # keep sorted\n", true},
		{"behind, at the end", "", "  # keep sorted", true},
		{"behind, before a statement", "", "  # keep sorted\ny = 1\n", true},
		{"below", "", "\n# keep sorted\n\ny = 1\n", true},
		{"below, before a load", "", "\n# keep sorted\n\nload(\"c\", \"c\")\n", true},
		{"below, at the end", "", "\n# keep sorted\n", true},
		{"after a load", "load(\"c\", \"c\")\n# keep sorted\n", "\n", true},
		{"after two statements on a line", "y = 1; z = 2\n# keep sorted\n", "\n", true},
		{"in a def", "def f():\n    # keep sorted\n    ", "\n    return x\n", true},

		{"in the statement above", "y = [1]  # keep sorted\n", "\n", false},
		{"behind a load above", "load(\"c\", \"c\")  # keep sorted\n", "\n", false},
		{"above the statement above", "# keep sorted\ny = 1\n", "\n", false},
		{"in the statement below", "", "\ny = [\n    1,  # keep sorted\n]\n", false},
		{"behind the statement below", "", "\ny = 1  # keep sorted\n", false},
		{"above a load", "# keep sorted\nload(\"c\", \"c\")\n", "\n", false},
		{"in a load below", "", "\nload(\n    \"c\",\n    \"c\",  # keep sorted\n)\n", false},
		{"below a load below", "", "\nload(\"c\", \"c\")\n# keep sorted\ny = 1\n", false},
		{"in a string", "y = \"# keep sorted\"\n", "\n", false},
		{"in a string of the statement", "", " + [\"# keep sorted\", v]\n", false},
	} {
		src, out := tc.before+list+tc.after, tc.before+sorted+tc.after
		for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBzl, filekind.KindBUCK, filekind.KindScl} {
			before := parser.ParseFile([]byte(src))
			err := verifyCSTOutput(before.Root().Green(), []byte(src), []byte(out), "test", kind)
			if (err == nil) != tc.want {
				t.Errorf("%s, %s: got %v", tc.name, kind, err)
			}
		}
	}

	// Loads can change places. The statements around them do not.
	const src = "load(\"b\", \"b\")\nload(\"a\", \"a\")\ny = 1\n# keep sorted\nx = [\"b\", \"a\"]\n"
	const want = "load(\"a\", \"a\")\nload(\"b\", \"b\")\ny = 1\n# keep sorted\nx = [\"a\", \"b\"]\n"
	before := parser.ParseFile([]byte(src))
	if err := verifyCSTOutput(before.Root().Green(), []byte(src), []byte(want), "x.bzl", filekind.KindBzl); err != nil {
		t.Errorf("sorted loads: %v", err)
	}
}

// "# keep sorted" applies only to the specific list it marks, not sibling lists
// in the same call, dict, or function body (#687).
func TestVerifyCSTOutputKeepSortedScopedToMarkedList(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{
			name:   "sibling call argument not marked",
			before: "f(\n    # keep sorted\n    srcs = [\"b\", \"a\"],\n    copts = [\"a\", \"a\"],\n)\n",
			after:  "f(\n    # keep sorted\n    srcs = [\"a\", \"b\"],\n    copts = [\"a\"],\n)\n",
			want:   false,
		},
		{
			name:   "marked call argument sorted while sibling unchanged",
			before: "f(\n    # keep sorted\n    other = [\"b\", \"a\", \"b\"],\n    copts = [\"a\", \"a\"],\n)\n",
			after:  "f(\n    # keep sorted\n    other = [\"a\", \"b\"],\n    copts = [\"a\", \"a\"],\n)\n",
			want:   true,
		},
		{
			name:   "other list in same def not marked",
			before: "def g():\n    # keep sorted\n    a = [\"b\", \"a\"]\n    b = [\"a\", \"a\"]\n    return a, b\n",
			after:  "def g():\n    # keep sorted\n    a = [\"a\", \"b\"]\n    b = [\"a\"]\n    return a, b\n",
			want:   false,
		},
		{
			name:   "keep sorted above def does not mark lists inside body",
			before: "# keep sorted\ndef g():\n    b = [\"a\", \"a\"]\n    return b\n",
			after:  "# keep sorted\ndef g():\n    b = [\"a\"]\n    return b\n",
			want:   false,
		},
		{
			name:   "sibling dict entry not marked",
			before: "x = {\n    # keep sorted\n    \"k\": [\"b\", \"a\"],\n    \"m\": [\"a\", \"a\"],\n}\n",
			after:  "x = {\n    # keep sorted\n    \"k\": [\"a\", \"b\"],\n    \"m\": [\"a\"],\n}\n",
			want:   false,
		},
		{
			name:   "inner list inside marked list not dropped",
			before: "x = [\n    # keep sorted\n    \"b\",\n    \"a\",\n    [\"c\", \"c\"],\n]\n",
			after:  "x = [\n    # keep sorted\n    \"a\",\n    \"b\",\n    [\"c\"],\n]\n",
			want:   false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBzl, filekind.KindBUCK, filekind.KindScl} {
				before := parser.ParseFile([]byte(tc.before))
				err := verifyCSTOutput(before.Root().Green(), []byte(tc.before), []byte(tc.after), "test", kind)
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
	for _, tc := range []struct{ name, src, faulty string }{
		{
			"element inside comment",
			"cc_library(name = \"a\", deps = [\"//z:z\", \":b\"  # why\n])\n",
			"cc_library(name = \"a\", deps = [\":b\",  # why \"//z:z\"\n])\n",
		},
		{
			"bracket inside comment",
			"x(srcs = [\n    \"b\",  # why\n    \"a\"])\n",
			"x(srcs = [\n    \"a\",\n    \"b\"  # why])\n",
		},
	} {
		for _, kind := range []filekind.Kind{filekind.KindBUILD, filekind.KindBUCK, filekind.KindStarlark} {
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
	for out, want := range map[string]bool{
		src: true, "x  =  f'a {b}'\n# c\n": true,
		"x = f'a  {b}'  # c\n": false, "x = f\"a {b}\"  # c\n": false, "x = 'a {b}'  # c\n": false, "y = f'a {b}'  # c\n": false,
	} {
		err := verifyFStrings([]byte(src), []byte(out), "x.bzl", filekind.KindBzlBuck)
		if (err == nil) != want || err != nil && !errors.Is(err, ErrInvalidFormattedOutput) {
			t.Errorf("%q: %v", out, err)
		}
	}
}

// Only the indentation of a docstring can change, and no other string.
func TestVerifyCSTOutputDocstring(t *testing.T) {
	const doc, moved = "\"\"\"a\n\n  b \n    c\n  \"\"\"\n", "\"\"\"a\n\n    b\n      c\n    \"\"\"\n"
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"docstring", "def f():\n  " + doc, "def f():\n    " + moved, true},
		{"raw", "def f():\n  r" + doc, "def f():\n    r" + moved, true},
		{"in a function in a block", "if x:\n  def f():\n    " + doc + "    y\n", "if x:\n  def f():\n    " + moved + "    y\n", true},
		{"one line", "def f(): " + doc, "def f():\n    " + moved, true},
		{"semicolon", "def f():\n  a;b\n", "def f():\n  a\n  b\n", true},

		{"spaces at line ends", "def f():\n  \"\"\"a\n  b  \n   \n  c\"\"\"\n", "def f():\n    \"\"\"a\n    b\n\n    c\"\"\"\n", true},
		{"spaces at line ends of Windows", "def f():\n  \"\"\"a\r\n  b  \r\n  c\"\"\"\n", "def f():\n    \"\"\"a\r\n    b\r\n    c\"\"\"\n", true},
		{"few spaces before the last quotes", "def f():\n    \"\"\"a\n    b\n  \"\"\"\n", "def f():\n  \"\"\"a\n  b\n\"\"\"\n", true},

		{"tab at a line end", "def f():\n  \"\"\"a\n  b\t\n  \"\"\"\n", "def f():\n  \"\"\"a\n  b\n  \"\"\"\n", false},
		{"tab on an empty line", "def f():\n  \"\"\"a\n\t\n  b\"\"\"\n", "def f():\n  \"\"\"a\n\n  b\"\"\"\n", false},
		{"space behind a backslash", "def f():\n  \"\"\"a\n  b\\ \n  c\"\"\"\n", "def f():\n  \"\"\"a\n  b\\\n  c\"\"\"\n", false},
		{"space behind the first line", "def f():\n  \"\"\"a \n  b\"\"\"\n", "def f():\n  \"\"\"a\n  b\"\"\"\n", false},
		{"space before the last quotes", "def f():\n  \"\"\"a\n  b \"\"\"\n", "def f():\n  \"\"\"a\n  b\"\"\"\n", false},
		{"text", "def f():\n  " + doc, "def f():\n    \"\"\"a\n\n    b\n      d\n    \"\"\"\n", false},
		{"indentation of one line", "def f():\n  " + doc, "def f():\n    \"\"\"a\n\n    b\n        c\n    \"\"\"\n", false},
		{"first line", "def f():\n  " + doc, "def f():\n    \"\"\" a\n\n    b\n      c\n    \"\"\"\n", false},
		{"one quote", "def f():\n  'a\\\n  b'\n", "def f():\n    'a\\\n    b'\n", false},
		{"second string", "def f():\n  1\n  " + doc, "def f():\n    1\n    " + moved, false},
		{"string of a file", doc, moved, false},
		{"string of a block", "if x:\n  " + doc, "if x:\n    " + moved, false},
		{"value", "def f():\n  x = " + doc, "def f():\n    x = " + moved, false},
		{"part of an expression", "def f():\n  " + doc[:len(doc)-1] + ".x\n", "def f():\n    " + moved[:len(moved)-1] + ".x\n", false},
	} {
		before := parser.ParseFile([]byte(tc.before))
		err := verifyCSTOutput(before.Root().Green(), []byte(tc.before), []byte(tc.after), "test", filekind.KindStarlark)
		if (err == nil) != tc.want {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
}

// The parser has no comments behind a token, and no names in front of the module of a load.
// The hash must see both in case that changes.
func TestProgramHasherBuiltTrees(t *testing.T) {
	seed := maphash.MakeSeed()
	hash := func(children ...syntax.GreenElement) (uint64, map[string]int) {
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
		return syntax.NodeElement(syntax.NewGreenNode(syntax.KindLoadBinding, []syntax.GreenElement{token(name)}))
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
	h := programHasher{seed: maphash.MakeSeed(), argumentOrder: true, argumentMemo: memo, comments: map[string]int{}, stack: new([]uint64)}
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
