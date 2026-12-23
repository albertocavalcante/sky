package checker

import (
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

func TestSilencedUnusedNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      string // names still reported, in order
	}{
		{"no comment", "def f():\n    x = 1\n", "x"},
		{"other comment", "def f():\n    x = 1  # unused for now\n", "x"},
		{"unused on the line", "def f():\n    x = 1  # @unused\n    y = 2\n", "y"},
		{"unused above", "def f():\n    # @unused, see below\n    # more text\n    x = 1\n    y = 2\n", "y"},
		{"unused after a long value", "def f():\n    x = dict(\n        a = 1,\n    )  # @unused\n    y = 2\n", "y"},
		{"unused after a blank line", "def f():\n    # @unused\n\n    x = 1\n", "x"},
		{"unused above a function", "# @unused\ndef f():\n    x = 1\n", "x"},
		{"buildifier on the line", "def f():\n    x = 1  # buildifier: disable=unused-variable\n    y = 2\n", "y"},
		{"buildozer, several rules", "def f():\n    x = 1  # buildozer: disable=print, unused-variable\n", ""},
		{"buildifier, other rule", "def f():\n    x = 1  # buildifier: disable=print\n", "x"},
		{"buildifier above a function", "# buildifier: disable=unused-variable\ndef f():\n    if True:\n        x = 1\n\ndef g():\n    y = 1\n", "y"},
		{"buildifier above a block", "def f():\n    # buildifier: disable=unused-variable\n    if True:\n        x = 1\n    y = 2\n", "y"},
		{"load, unused", "load(\":a.bzl\", \"a\")  # @unused\nload(\":b.bzl\", \"b\")\n", "b"},
		{"load, buildifier", "load(\":a.bzl\", \"a\")  # buildifier: disable=load\nload(\":b.bzl\", \"b\")\n", "b"},
		{"load, rule for variables", "load(\":a.bzl\", \"a\")  # buildifier: disable=unused-variable\n", "a"},
		{"one name of a load", "load(\n    \":a.bzl\",\n    \"a\",  # @unused\n    \"b\",\n)\n", "b"},
		{"unused, two statements on the line", "def f():\n    x = 1; y = 2  # @unused\n", "x"},
		{"unused on the first line of a long value", "def f():\n    x = dict(  # @unused\n        a = 1,\n    )\n", "x"},
		{"unused, some names of a tuple", "def f(c):\n    (\n        x,  # @unused\n        y,\n    ) = c\n", "x y"},
		{"unused, a tuple", "def f(c):\n    x, y = c  # @unused\n", ""},
		{"unused above a one-line function", "# @unused\ndef f(): x = 1\n", "x"},
		{"unused, a type annotation", "def f():\n    x: int = 1  # @unused\n", ""},
		{"buildifier after a function header", "def f():  # buildifier: disable=unused-variable\n    x = 1\n", "x"},
		{"buildifier after a block header", "def f(c):\n    if c:  # buildifier: disable=unused-variable\n        x = 1\n", "x"},
		{"buildifier above elif", "def f(c):\n    if c:\n        x = 1\n    # buildifier: disable=unused-variable\n    elif not c:\n        y = 1\n", "y"},
		{"load, two on the line", "load(\":a.bzl\", \"a\"); load(\":b.bzl\", \"b\")  # @unused\n", "a"},
		{"load, alias", "load(\n    \":a.bzl\",\n    a = \"x\",  # @unused\n    b = \"y\",\n)\n", "b"},
		{"after a BOM", "\ufeffdef f():\n    x = 1  # @unused\n    y = 2\n", "y"},
		{"tab indentation, which buildifier cannot read", "def f():\n\tx = 1  # @unused\n", "x"},
		{"in a string", "def f():\n    x = \"# @unused\"\n", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.ReportUnused = true
			opts.Types = builtins.IgnoredTypes
			diags, err := New(opts).CheckFile("a.bzl", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range diags {
				if d.Code == "unused" {
					got = append(got, strings.Split(d.Message, `"`)[1])
				}
			}
			if want := strings.Fields(tc.want); !slices.Equal(got, want) {
				t.Errorf("reported %q, want %q", got, want)
			}
		})
	}
}
