package printer_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/printer"
)

func formatAs(t *testing.T, typ build.FileType, src string) string {
	t.Helper()
	parse := build.ParseBuild
	switch typ {
	case build.TypeBzl:
		parse = build.ParseBzl
	case build.TypeModule:
		parse = build.ParseModule
	}
	f, err := parse("pkg/file", []byte(src))
	if err != nil {
		t.Fatalf("parsing %q: %v", src, err)
	}
	return string(printer.Format(f))
}

func TestFormatKeepsCommentsOfRemovedNodes(t *testing.T) {
	const (
		bzl    = build.TypeBzl
		pkg    = build.TypeBuild
		module = build.TypeModule
	)
	tests := []struct {
		name      string
		typ       build.FileType
		src, want string
	}{
		{"loads without comments", bzl, `
load(":a.bzl", "b")
load(":a.bzl", "a")
`, `
load(":a.bzl", "a", "b")
`},
		{"comment on a later load", bzl, `
load(":a.bzl", "a")

# TODO(b/123): remove once migrated.
load(":a.bzl", "b")  # buildifier: disable=deprecated-function
load(":a.bzl", "c")
`, `
load(":a.bzl", "a", "c")

# TODO(b/123): remove once migrated.
load(":a.bzl", "b")  # buildifier: disable=deprecated-function
`},
		{"comment on the first load", bzl, `
# Helpers.
load(":a.bzl", "a")
load(":a.bzl", "b")
`, `
# Helpers.
load(":a.bzl", "a", "b")
`},
		{"directive on the first load", bzl, `
load(":a.bzl", "a")  # @unused
load(":a.bzl", "b")
`, `
load(":a.bzl", "a")  # @unused
load(":a.bzl", "b")
`},
		{"directive in upper case", bzl, `
load(":a.bzl", "a")  # Buildifier: Disable=x
load(":a.bzl", "b")
`, `
load(":a.bzl", "a")  # Buildifier: Disable=x
load(":a.bzl", "b")
`},
		{"comments inside a later load", bzl, `
load(":a.bzl", "z")
load(
    # module
    ":a.bzl",  # suffix
    # before
    "b",  # after
    # tail
)
`, `
load(
    # module
    ":a.bzl",  # suffix
    # before
    "b",  # after
    "z",
    # tail
)
`},
		{"duplicate load symbols", bzl, `
load(
    ":a.bzl",
    # one
    "a",  # two
    # three
    "a",  # four
)
`, `
load(
    ":a.bzl",
    # three
    # one
    # two
    "a",  # four
)
`},
		{"sorted duplicate", pkg, `
r(
    name = "a",
    deps = [
        "//z",
        "//net",
        "//net:net",  # TODO(b/1): needed on windows
    ],
)
`, `
r(
    name = "a",
    deps = [
        "//net",  # TODO(b/1): needed on windows
        "//z",
    ],
)
`},
		{"both duplicates have a comment", pkg, `
r(deps = [
    "//net",  # one
    "//net",  # two
])
`, `
r(deps = [
    # two
    "//net",  # one
])
`},
		{"line comment before the last duplicate", pkg, `
r(deps = [
    "//net",
    "//a",
    # TODO: remove after migration
    "//net",
])
`, `
r(deps = [
    # TODO: remove after migration
    "//net",
    "//a",
])
`},
		{"heading before a duplicate stays with its section", pkg, `
r(deps = [
    "//net",
    # Section
    "//net",  # why
    "//a",
])
`, `
r(deps = [
    "//net",  # why
    # Section
    "//a",
])
`},
		{"keep sorted in bzl", bzl, `
# keep sorted
X = [
    "b",
    "a",
    "b",  # why
]
`, `
# keep sorted
X = [
    "a",
    "b",  # why
]
`},
		{"joined label", pkg, `
r(deps = [
    "//net",
    "//net" + ":net",  # why
    "//z" + x,  # kept
])
`, `
r(deps = [
    "//net",  # why
    "//z" + x,  # kept
])
`},
		{"use_repo", module, `
use_repo(
    ext,
    "b",
    "a",
    "b",  # why
)
`, `
use_repo(
    ext,
    "a",
    "b",  # why
)
`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := strings.TrimPrefix(tt.want, "\n")
			got := formatAs(t, tt.typ, tt.src)
			if got != want {
				t.Fatalf("got\n%s\nwant\n%s", got, want)
			}
			if again := formatAs(t, tt.typ, got); again != got {
				t.Errorf("second pass changed the output:\n%s", again)
			}
		})
	}
}

// Upstream reads a comment after a line with only "):" as a comment on the
// first statement of the block, also when it printed the line itself.
func TestFormatKeepsHeaderComments(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"if", `
def f():
    if foo(x,
           y):  # why
        # inside
        pass
`, `
def f():
    if foo(
        x,
        y,
    ):  # why
        # inside
        pass
`},
		{"elif", `
def f():
    if a:
        pass
    elif not (
        b and c
    ):  # why
        pass
`, `
def f():
    if a:
        pass
    elif not (
        b and c
    ):  # why
        pass
`},
		{"for", `
def f():
    for x in sorted(a,
                    key = b):  # why
        if x:
            pass
`, `
def f():
    for x in sorted(
        a,
        key = b,
    ):  # why
        if x:
            pass
`},
		{"comment block", `
def f():
    if (
        a
    ):  # why
        # block

        pass
`, `
def f():
    if (
        a
    ):  # why
        # block

        pass
`},
		{"joined header", `
def f():
    if foo(
    ):  # why
        pass
`, `
def f():
    if foo():  # why
        pass
`},
		{"def without parameters", `
def e():  # zero
    pass

x = 1

def f():  # one
    def g() -> int:  # two
        # inside
        pass

def h(
):  # three
    pass
`, `
def e():  # zero
    pass

x = 1

def f():  # one
    def g() -> int:  # two
        # inside
        pass

def h():  # three
    pass
`},
		{"def with parameters", `
def f(
        a,
):  # one
    def g(a):  # two
        pass
`, `
def f(
        a,
):  # one
    def g(a):  # two
        pass
`},
		{"def in one line", `
def f(): pass  # why
`, `
def f():
    pass  # why
`},
		{"two comments at the end of the parameters", `
def f(a,
      b  # one
      ):  # two
    pass
`, `
def f(
        a,
        b,  # one
):  # two
    pass
`},
		{"comment in the block", `
def f():
    if foo(
        a,
    ):
        # inside
        pass
`, `
def f():
    if foo(
        a,
    ):
        # inside
        pass
`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := strings.TrimPrefix(tt.want, "\n")
			got := formatAs(t, build.TypeBzl, tt.src)
			if got != want {
				t.Fatalf("got\n%s\nwant\n%s", got, want)
			}
			f, err := build.ParseBzl("x.bzl", []byte(got))
			if err != nil {
				t.Fatal(err)
			}
			unchanged, _ := build.ParseBzl("x.bzl", []byte(got))
			if again := string(printer.FormatWithoutRewriting(f)); again != got {
				t.Errorf("second pass changed the output:\n%s", again)
			}
			if !reflect.DeepEqual(f, unchanged) {
				t.Error("printing changed the tree")
			}
		})
	}
}

// Upstream has no place for a comment before the "]" of an index. It gives the
// comment to the next node, and loses it before an else.
func TestFormatKeepsCommentsInIndex(t *testing.T) {
	for _, tt := range []struct{ name, src, want string }{
		{"next statement", "x = a[\n    b\n    # why\n]\ny = 1\n", "# why\nx = a[b]\ny = 1\n"},
		{"end of file", "x = a[\n    b:\n    # why\n]\n", "# why\nx = a[b:]\n"},
		{"next element", "x = [\n    a[\n        b\n        # one\n        # two\n    ],\n    # three\n    c,\n]\n", "x = [\n    # one\n    # two\n    a[b],\n    # three\n    c,\n]\n"},
		{
			"else",
			"def f():\n    if a:\n        x = a[\n            b\n            # why\n        ]\n    else:\n        pass\n",
			"def f():\n    if a:\n        # why\n        x = a[b]\n    else:\n        pass\n",
		},
		{"not at the end", "x = a[\n    # why\n    b]\n", "x = a[\n# why\nb]\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := formatAs(t, build.TypeBzl, tt.src)
			if got != tt.want {
				t.Fatalf("got\n%s\nwant\n%s", got, tt.want)
			}
			if again := formatAs(t, build.TypeBzl, got); again != got {
				t.Errorf("second pass changed the output:\n%s", again)
			}
		})
	}
}

// Upstream gives a comment to the last node that ends before it. That can be
// in another statement, or a node of which it does not print the comments.
func TestFormatKeepsCommentsInStatement(t *testing.T) {
	for _, tt := range []struct{ name, src, want string }{
		{"after not in an if", "y = 1\nif (not  # why\n        a):\n    pass\n", "y = 1\nif (\n    # why\n    not a\n):\n    pass\n"},
		{"after not in an elif", "if a:\n    pass\nelif (not  # why\n        b):\n    pass\n", "if a:\n    pass\nelif (\n    # why\n    not b\n):\n    pass\n"},
		{"first statement", "if (not  # why\n        a):\n    pass\n", "if (\n    # why\n    not a\n):\n    pass\n"},
		{"after a comma", "x = [\n    b  # one\n    ,  # two\n    c,\n]\n", "x = [\n    # two\n    b,  # one\n    c,\n]\n"},
		{"in a load", "load(\":a.bzl\",\n    \"b\"  # one\n    ,  # two\n    \"c\")\n", "load(\n    \":a.bzl\",\n    # two\n    \"b\",  # one\n    \"c\",\n)\n"},
		{"in an alias", "load(\":a.bzl\",\n    b  # one\n    =  # two\n    \"c\")\n", "load(\n    \":a.bzl\",\n    # two\n    b = \"c\",  # one\n)\n"},
		{
			"last lines of the parameters",
			"def f(\n        a,\n        # why\n        # b\n):\n    \"\"\"Doc.\"\"\"\n",
			"def f(\n        a,\n        # why\n        # b\n):\n    \"\"\"Doc.\"\"\"\n",
		},
		{"two comments after one parameter", "def f(a,  # one\n):  # two\n    pass\n", "def f(\n        a,  # one\n):  # two\n    pass\n"},
		{"only a comment in the parameters", "def f(\n        # why\n):\n    pass\n", "def f(\n        # why\n):\n    pass\n"},
		{"line in an alias", "load(\":a.bzl\",\n    b =\n    # one\n    \"c\")\n", "load(\n    \":a.bzl\",\n    # one\n    b = \"c\",\n)\n"},
		{"def in an else", "if a:\n    pass\nelse:\n    def f():  # why\n        pass\n", "if a:\n    pass\nelse:\n    def f():  # why\n        pass\n"},
		{"clause", "x = [\n    a\n    for  # why\n    a in b\n]\n", "x = [\n    a\n    # why\n    for a in b\n]\n"},
		{"implicit tuple", "x = a[\n    b\n    # why\n], c\n", "# why\nx = a[b], c\n"},
		{
			"moving a comment moves another",
			"x = f(lambda x  # one\n      :  # two\n      (a[  # three\n          b  # four\n      ])  # five\n      )\n",
			"x = f(\n    # one\n    # two\n    # five\n    lambda x: (a[\n    # three\n    b]),  # four\n)\n",
		},
		{"implicit tuple on several lines", "x = (a), (not  # why\n    b)\n", "x = (\n    (a),\n    # why\n    (not b),\n)\n"},
		{"implicit tuple in an index", "x = a[\n    b,  # why\n    c\n]\n", "x = a[(\n    b,  # why\n    c,\n)]\n"},
		{"implicit tuple in a clause", "x = [\n    a\n    for a,  # why\n    b in c\n]\n", "x = [\n    a\n    for (\n        a,  # why\n        b,\n    ) in c\n]\n"},
		{"called expression", "x(a[\n    b\n    # why\n](c))\n", "x(\n    # why\n    a[b](c),\n)\n"},
		{"end of a joined elif", "if a:\n    pass\nelif ((lambda x  # one\n        : b)):  # two\n    pass\n", "if a:\n    pass\nelif (\n    # two\n    (lambda x: b)  # one\n):\n    pass\n"},
		{"elif without parentheses", "if a:\n    pass\nelif a[\n    b\n    # why\n]:\n    pass\n", "if a:\n    pass\nelif (\n    # why\n    a[b]\n):\n    pass\n"},
		{"not after another element", "x = [a, (not  # why\n    b)]\n", "x = [a, (\n    # why\n    not b\n)]\n"},
		{"end of index before call", "x = a[0  # why\n].get(\n    c)\n", "# why\nx = a[0].get(\n    c,\n)\n"},
		{"if not as first statement of else", "if a:\n    pass\nelse:\n    if (not  # why\n        b):\n        pass\n", "if a:\n    pass\nelif (\n    # why\n    not b\n):\n    pass\n"},
		{"not as first statement of else", "if a:\n    pass\nelse:\n    (not  # why\n        b)\n", "if a:\n    pass\nelse:\n    (\n        # why\n        not b\n    )\n"},
		{"after in of comprehension", "x = [i for i in  # why\n     z]\n", "x = [\n    i\n    for i in\n    # why\n    z\n]\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := formatAs(t, build.TypeBzl, tt.src)
			if got != tt.want {
				t.Fatalf("got\n%s\nwant\n%s", got, tt.want)
			}
			if again := formatAs(t, build.TypeBzl, got); again != got {
				t.Errorf("second pass changed the output:\n%s", again)
			}
		})
	}
}
