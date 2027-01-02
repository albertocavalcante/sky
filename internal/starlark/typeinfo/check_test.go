package typeinfo

import (
	"context"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
)

func TestCheck(t *testing.T) {
	for _, tt := range []struct{ name, src, at, want string }{
		{"operator", `x = 1 + "a"`, `1 + "a"`, `operator "+" not supported for types "Literal[1]" and "Literal["a"]"`},
		{"unary operator", `x = -"a"`, `-"a"`, `operator "-" is not supported for type "Literal["a"]"`},
		{"member", `x = "a".pour()`, `"a".pour`, `cannot access field "pour" for type "Literal["a"]"`},
		{"member of a list", "def f():\n  tea = [1]\n  tea.pour()", "tea.pour", `cannot access field "pour" for type "list[int]"`},
		{"index", `x = [1]["a"]`, `[1]["a"]`, `cannot index "list[int]" with type "Literal["a"]"`},
		{"index of a tuple", `x = (1, 2)[5]`, `(1, 2)[5]`, `index 5 is out of range for type tuple[Literal[1], Literal[2]]`},
		{"no index", `x = 1[0]`, `1[0]`, `type "Literal[1]" is not indexable`},
		{"call", `x = [1]()`, `[1]()`, `type "list[int]" is not callable`},
		{"loop", "def f():\n  for x in 1:\n    pass", `1`, `type "Literal[1]" is not iterable`},
		{"unpacking", `a, b = (1, 2, 3)`, `(1, 2, 3)`, `tuple size mismatch, 2 on left-hand side and 3 on right-hand side`},
		{"annotation", `x: int = None`, `None`, `expression of type "None" cannot be assigned to variable of type "int"`},
		{"default None", "def f(x: int = None):\n  pass", `None`, `default of type "None" cannot be assigned to parameter of type "int"`},
		{"argument None", "def f(x: int):\n  pass\nf(None)", `None`, `argument of type "None" cannot be assigned to parameter of type "int"`},
		{"result None", "def f() -> int:\n  return None", `None`, `expression of type "None" cannot be returned from a function with result type "int"`},
		{name: "None or a value", src: "def f(x: int | None = None) -> int | None:\n  return x\nf(None)"},

		{"string None", `x = "None" + 1`, `"None" + 1`, `operator "+" not supported for types "Literal["None"]" and "Literal[1]"`},

		{name: "default of get", src: "tools = {'os': 'linux'}\ndeps = tools.get('deps', []) + ['a']"},
		{name: "default of pop", src: "x = {'a': 1}.pop('b', 'x').upper()"},
		{name: "default of setdefault", src: "x = {'a': 1}.setdefault('b', 'x').upper()"},
		{name: "characters", src: "x = 'a'.elems().index('a')"},
		{name: "type of a Buck2 type", src: "x = str.type"},
		{name: "annotation of a host", src: "x: dict[str, typing.Any] = {'a': 'b'}\nx['c'] = []\nx['c'].append(1)"},
		{name: "right operator", src: `x = "a" + "b" * 2`},
		{name: "value of a caller", src: "def f(tea):\n  return tea.pour() + 1"},
		{name: "loaded", src: "load('a', 'tea')\nx = tea[1].pour"},
		{name: "one type of two fits", src: "def f(c):\n  tea = 1\n  if c:\n    tea = 'a'\n  return tea.upper()"},
		{name: "None behind a condition", src: "tea = None\nx = tea.pour() if tea else 1"},
		{name: "broken condition on None", src: "tea = None\ndef f():\n  return tea[0] + tea if tea else -tea"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := open(t, tt.src, builtins.Environment{}).Check(t.Context(), "a.star", []byte(tt.src))
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if len(got) != 0 {
					t.Errorf("problems: %v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Message != tt.want || textOf(tt.src, got[0]) != tt.at {
				t.Errorf("problems: %v, want %q at %q", got, tt.want, tt.at)
			}
		})
	}
}

// textOf returns the text of a problem that is on one line.
func textOf(src string, d checker.Diagnostic) string {
	line := []rune(strings.Split(src, "\n")[d.Pos.Line-1])
	return string(line[d.Pos.Col-1 : d.End.Col-1])
}

// Columns count characters, and a byte order mark as one, like those of the checker.
func TestCheckPosition(t *testing.T) {
	src := "\ufeffx = ['é😀', 1 + 'a']"
	got, err := open(t, strings.TrimPrefix(src, "\ufeff"), builtins.Environment{}).Check(t.Context(), "a.star", []byte(src))
	if err != nil || len(got) != 1 || textOf(src, got[0]) != "1 + 'a'" {
		t.Errorf("problems: %v, %v", got, err)
	}
}

func TestAddCheck(t *testing.T) {
	src := "a = 1\nb = 1 + 'a'\nc = 1\n"
	at := func(line int32, code string) checker.Diagnostic {
		return checker.Diagnostic{Pos: syntax.MakePosition(nil, line, 1), Code: code}
	}
	for _, tt := range []struct {
		found []checker.Diagnostic
		want  []string
	}{
		{nil, []string{"type-error"}},
		{[]checker.Diagnostic{at(1, "unused"), at(3, "undefined")}, []string{"unused", "type-error", "undefined"}},
		{[]checker.Diagnostic{at(3, "parse-error")}, []string{"parse-error"}},
	} {
		all, err := open(t, src, builtins.Environment{}).AddCheck(t.Context(), "a.star", []byte(src), tt.found)
		var got []string
		for _, d := range all {
			got = append(got, d.Code)
		}
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("codes: %v, %v, want %v", got, err, tt.want)
		}
	}
}

func TestCheckCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := open(t, "x = 1 + 'a'", builtins.Environment{}).Check(ctx, "a.star", nil); err == nil {
		t.Error("no error after the context ended")
	}
}

func TestCheckOpaque(t *testing.T) {
	bazel := builtins.Environment{Names: []string{"depset"}, OpaqueConstructors: []string{"depset"}}
	for _, tt := range []struct {
		src  string
		env  builtins.Environment
		want string
	}{
		{"def f():\n  files = depset(['a'])\n  for x in files:\n    pass", bazel, `type "depset" is not iterable`},
		{"x = [f for f in depset(['a'])]", bazel, `type "depset" is not iterable`},
		{"x = depset(['a']) + depset(['b'])", bazel, `operator "+" not supported for types "depset" and "depset"`},
		{"x = depset(['a']) | depset(['b'])", bazel, `operator "|" not supported for types "depset" and "depset"`},
		{"x = ['a'] + depset(['b'])", bazel, `operator "+" not supported for types "list[string]" and "depset"`},

		{"x = [f for f in depset(['a']).to_list()]", bazel, ""},
		{"x = depset(['a'], transitive = [depset(['b'])])\ny = 1 if x else 2", bazel, ""},
		{"def f(files):\n  return files + depset()", bazel, ""},
		{"def f(files):\n  if type(files) == 'list':\n    files = depset(files)\n  return [x for x in files]", bazel, ""},
		{"def f(c):\n  files = depset()\n  if c:\n    files = files.to_list()\n  return [x for x in files]", bazel, ""},
		{"def depset(x):\n  return x\ny = depset([1]) + depset([2])", bazel, ""},
		{"load('a', 'depset')\ny = depset([1]) + depset([2])", bazel, ""},

		// Another host can have a depset with other rules, or none.
		{"x = depset(['a']) + depset(['b'])", builtins.Environment{Names: []string{"depset"}}, ""},
		{"x = depset(['a']) + depset(['b'])", builtins.Environment{}, ""},
	} {
		got, err := open(t, tt.src, tt.env).Check(t.Context(), "a.bzl", []byte(tt.src))
		if err != nil {
			t.Fatal(err)
		}
		var text string
		for _, d := range got {
			text += d.Message
		}
		if text != tt.want {
			t.Errorf("%s:\n  %q, want %q", tt.src, text, tt.want)
		}
	}
}

func TestCheckTypeNames(t *testing.T) {
	buck2 := builtins.Environment{Names: []string{"Artifact", "Label", "Provider"}, TypeNames: []string{"Artifact", "Label"}}
	const label = `argument of type "Label" cannot be assigned to parameter of type "Artifact"`
	for _, tt := range []struct{ name, src, want string }{
		{"language value", "def f() -> Artifact:\n  return 'a'", `expression of type "Literal["a"]" cannot be returned from a function with result type "Artifact"`},
		{"default", "def f(x: Artifact = None):\n  pass", `default of type "None" cannot be assigned to parameter of type "Artifact"`},
		{"other type", "def f(x: Artifact):\n  pass\ndef g(x: Label):\n  f(x)", label},
		{"for a language type", "def f(x: Artifact) -> str:\n  return x", `expression of type "Artifact" cannot be returned from a function with result type "string"`},
		{"list of a name that is not known", "def f() -> list[Provider]:\n  return 1", `expression of type "Literal[1]" cannot be returned from a function with result type "list[Unknown]"`},

		{name: "same type", src: "def f(x: Artifact) -> list[Artifact]:\n  return [x]"},
		{name: "one of two", src: "def f(x: Artifact) -> Artifact | None:\n  return x"},
		{name: "operations", src: "def f(x: Artifact, y):\n  for a in x:\n    pass\n  return [x[y], x[1:], x.a.b, x(y), x + x, -x, y in x, x % y, x < x]"},
		{name: "name that is not known", src: "def f(x: Provider) -> Provider:\n  return 1"},
		{name: "element that is not known", src: "def f() -> list[Provider]:\n  return [1]"},
		{name: "name of the file", src: "Artifact = record(a = int)\ndef f() -> Artifact:\n  return 1"},
		{name: "loaded name", src: "load('a', 'Artifact')\ndef f() -> Artifact:\n  return 1"},
		{name: "name that the host lacks", src: "def f() -> File:\n  return 1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := open(t, tt.src, buck2).Check(t.Context(), "a.bzl", []byte(tt.src))
			if err != nil {
				t.Fatal(err)
			}
			var text string
			for _, d := range got {
				text += d.Message
			}
			if text != tt.want {
				t.Errorf("%q, want %q", text, tt.want)
			}
		})
	}
}
