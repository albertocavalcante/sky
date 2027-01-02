package lsp

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/albertocavalcante/sky/internal/protocol"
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
		{"after append", "cups = [1]\ncups.append('tea')\nprint(c|ups)\n", "cups: list[int | string] = [1]"},
		{"after index assignment", "def f():\n    d = {'a': 1}\n    d['b'] = 'tea'\n    return |d\n", "d: dict[string, int | string]"},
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

// The cursor is at |. A name behind it is replaced.
func TestCompleteInferredMembers(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for _, tt := range []struct{ name, src, want, not string }{
		{"result of a method", "def f():\n    \"a\".split(\",\").|\n", "append", "split"},
		{"string literal", "x = \"a\".|\n", "split", "append"},
		{"started name", "x = \"a\".sp|\n", "split", "upper"},
		{"started name in front of others", "x = \"a\".sp|lit(\",\")\n", "split", "upper"},
		{"result of a builtin", "x = sorted([2, 1]).|\n", "append", "keys"},
		{"alias", "a = {\"k\": 1}\nb = a\nc = b.|\n", "keys", "append"},
		{"element", "names = [\"a\"]\nx = names[0].|\n", "upper", "append"},
		{"value of a dict", "d = {\"a\": [1]}\nx = d[\"a\"].|\n", "append", "keys"},
		{"loop variable", "def f():\n    for n in [\"a\"]:\n        n.|\n", "upper", "append"},
		{"two branches", "def f(c):\n    x = None\n    if c:\n        x = \"a\"\n    return x.|\n", "upper", "append"},
		{"annotated parameter", "def f(tea: list[int]):\n    tea.|\n", "append", "split"},
		{"keyword parameters", "def f(**teas):\n    teas.|\n", "keys", "split"},
		{"parentheses", "x = (\"a\" + \"b\").|\n", "upper", "append"},
		{"next line", "x = (\"a\"\n    .|\n)\n", "upper", "append"},
		{"byte order mark", "\ufeffx = sorted([1]).|\n", "append", "keys"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := completeMarked(t, tt.src)
			if !slices.Contains(got, tt.want) || slices.Contains(got, tt.not) {
				t.Errorf("completion = %v, want %s and not %s", got, tt.want, tt.not)
			}
		})
	}
	for name, src := range map[string]string{
		"parameter":                    "def f(tea):\n    tea.|\n",
		"parameter that is set later":  "def f(tea):\n    tea.|\n    tea = \"a\"\n",
		"parameter of a lambda":        "tea = []\nf = lambda tea: tea.|\n",
		"comprehension":                "def f(xs):\n    tea = []\n    return [tea.| for tea in xs]\n",
		"unknown in one branch":        "def f(c, g):\n    tea = \"a\" if c else g()\n    tea.|\n",
		"unknown in another statement": "def f(c, ctx):\n    tea = ctx.attr.deps\n    if c:\n        tea = \"\"\n    tea.|\n",
		"string or list":               "def f(c):\n    tea = \"a\" if c else [1]\n    tea.|\n",
		"member of a string":           "tea = \"a\"\ntea.split.|\n",
		"loaded":                       "load(\"a.star\", \"tea\")\nx = tea.leaf.|\n",
		"number":                       "x = 1.|\n",
		"int":                          "x = len(\"a\").|\n",
		"nothing":                      ".|\n",
	} {
		if got := completeMarked(t, src); len(got) != 0 {
			t.Errorf("%s: completion = %v, want none", name, got)
		}
	}
}

func completeMarked(t *testing.T, marked string) []string {
	t.Helper()
	s, _ := projectServer(t)
	uri := pathToURI(filepath.Join(t.TempDir(), "a.star"))
	before, after, _ := strings.Cut(marked, "|")
	s.documents[uri] = &Document{URI: uri, Content: before + after}
	params, err := json.Marshal(protocol.CompletionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
		Position: protocol.Position{
			Line:      uint32(strings.Count(before, "\n")),
			Character: uint32(len(utf16.Encode([]rune(before[strings.LastIndex(before, "\n")+1:])))),
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.handleCompletion(t.Context(), params, nil)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, item := range result.(*protocol.CompletionList).Items {
		labels = append(labels, item.Label)
	}
	return labels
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
