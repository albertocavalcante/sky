package lsp

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// A | in the source is the position of the request.
func hoverMarked(t *testing.T, s *Server, uri, marked string) string {
	t.Helper()
	before, after, ok := strings.Cut(marked, "|")
	if !ok {
		t.Fatalf("no position in %q", marked)
	}
	line := strings.Count(before, "\n")
	column := len(utf16.Encode([]rune(before[strings.LastIndex(before, "\n")+1:])))
	return hoverAt(t, s, uri, before+after, line, column)
}

func TestHoverInferredTypes(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for _, tt := range []struct{ name, src, want string }{
		{"list", "cu|ps = [1, 2]\n", "cups: list[int] = [1, 2]"},
		{"dict", `si|zes = {"tall": 1}`, `sizes: dict[string, int] = {"tall": 1}`},
		{"operator", "one = 1\nt|wo = one + 1\n", "two: int = one + 1"},
		{"builtin", `n|um = len("tea")`, `num: int = len("tea")`},
		{"method", `pa|rts = "a,b".split(",")`, `parts: list[string] = "a,b".split(",")`},
		{"use of a global", "cups = [1]\nprint(c|ups)\n", "cups: list[int] = [1]"},
		{"unpacked global", "a, b|b = (1, \"s\")\n", `bb: string = "s"`},
		{"global unpacked from a name", "pair = (1, \"s\")\na, b|b = pair\n", "bb: string\n(a, bb) = pair"},
		{"global assigned again", "c|up = 1\ncup = \"a\"\n", "cup = \"a\""},
		{"unknown in one branch", "def f(c):\n    x = 1\n    if c:\n        x = c()\n    return |x\n", ""},
		{"loop variable", "def f():\n    for cup in [\"a\"]:\n        print(c|up)\n", "cup: string"},
		{"both branches", "def f(c):\n    if c:\n        x = \"a\"\n    else:\n        x = 1\n    print(|x)\n", "x: string | int"},
		{"comprehension", "xs = [cu|p for cup in [1]]\n", "cup: int"},
		{"default", "def f(n = 1):\n    m = n\n    return |m\n", ""},
		{"nested function", "def f():\n    def pour(tea, n = 1):\n        pass\n    return po|ur\n", "def pour(tea, n = 1)"},
		{"another name of a function", "def pour(tea):\n    pass\n\nser|ve = pour\n", "def pour(tea)\nserve = pour"},
		{"function or number", "def pour():\n    pass\n\ndef f(c):\n    x = pour\n    if c:\n        x = 1\n    return |x\n", "x: function | int"},
		{"lambda", "def f():\n    pour = lambda tea: tea\n    return po|ur\n", "pour: function"},
		{"global lambda", "po|ur = lambda tea: tea\n", "pour: function\npour = lambda tea: tea"},
		{"builtin function", "def f():\n    size = len\n    return si|ze\n", "size: function"},
		{"functions in a list", "a|ll = [len]\n", "all: list[function] = [len]"},
		{"functions in a dict and tuples", "def f():\n    d = {\"a\": (len, 1)}\n    return |d\n", "d: dict[string, tuple[function, int]]"},
		{"first of two assignments", "def f(c):\n    |x = 1\n    if c:\n        x = \"a\"\n    return x\n", "x: int"},
		{"use of a parameter", "def f(tea: str):\n    return t|ea\n", "tea: string"},
		{"shadowed builtin", "def f(len):\n    n = len(\"a\")\n    return |n\n", ""},
		{"byte order mark", "\ufeffcups = [1]\nprint(cu|ps)\n", "cups: list[int] = [1]"},
		{"emoji", "def f():\n    n = 1\n    return (\"🍵\", |n)\n", "n: int"},
		{"unknown", "def f(tea):\n    cup = tea.pour()\n    return cu|p\n", ""},
		{"unknown global", "cu|p = make_tea()\n", "cup = make_tea()"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := projectServer(t)
			got := hoverMarked(t, s, pathToURI(filepath.Join(t.TempDir(), "a.star")), tt.src)
			if tt.want == "" {
				if strings.Contains(got, "```") {
					t.Errorf("hover = %q, want no type", got)
				}
				return
			}
			if want := "```starlark\n" + tt.want + "\n```\n"; !strings.HasPrefix(got, want) {
				t.Errorf("hover = %q, want %q", got, want)
			}
		})
	}
}

// Each host has its own functions, so a core name can be missing or mean another one.
func TestHoverTypesOfHost(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for _, tt := range []struct{ marker, file, src, want string }{
		{"MODULE.bazel", "BUILD.bazel", "cu|ps = [1]\ncups += [2]\n", "cups = [1]"},
		{"MODULE.bazel", "defs.bzl", "si|ze = len([1])\n", "size: int = len([1])"},
		{"MODULE.bazel", "defs.bzl", "ra|w = bytes(\"a\")\n", "raw = bytes(\"a\")"},
		{".buckconfig", "defs.bzl", "si|ze = len([1])\n", "size: int = len([1])"},
	} {
		base := t.TempDir()
		createTestFile(t, base, tt.marker, "")
		s, _ := projectServer(t)
		got := hoverMarked(t, s, pathToURI(filepath.Join(base, tt.file)), tt.src)
		if !strings.HasPrefix(got, "```starlark\n"+tt.want) {
			t.Errorf("%s with %s: hover = %q, want %q", tt.file, tt.marker, got, tt.want)
		}
	}
}
