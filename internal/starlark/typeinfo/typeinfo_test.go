package typeinfo

import (
	"context"
	"strings"
	"testing"

	"github.com/albertocavalcante/starlark-cst-go/ast"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	hir "github.com/albertocavalcante/starlark-hir-go"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/hirhost"
)

func open(t *testing.T, src string, env builtins.Environment) *File {
	t.Helper()
	parsed := parser.ParseFile([]byte(src))
	tree, ok := ast.AsFile(parsed.Root())
	if !ok {
		t.Fatal("the root is not a File")
	}
	return New(tree, hir.New(tree, "", hirhost.Of(env)), env)
}

func TestVariable(t *testing.T) {
	for _, tt := range []struct {
		name, src, want string // the type of the last tea in src
		once            bool
		env             builtins.Environment
	}{
		{name: "list", src: "tea = [1]\nprint(tea)", want: "list[int]", once: true},
		{name: "literal", src: "tea = 1", want: "int", once: true},
		{name: "two assignments", src: "def f(c):\n  tea = 1\n  if c:\n    tea = None\n  return tea", want: "int | None"},
		{name: "one of them is unknown", src: "def f(c):\n  tea = 1\n  if c:\n    tea = c\n  return tea"},
		{name: "parameter", src: "def f(tea):\n  return tea"},
		{name: "annotation", src: "def f(tea: str):\n  return tea", want: "string", once: true},
		{name: "loaded", src: "load('a', 'tea')\nprint(tea)"},
		{name: "nothing binds it", src: "print(tea)"},
		{name: "member", src: "x = [1]\nx.tea"},
		{name: "builtin", src: "tea = len('')", want: "int", once: true},
		{name: "builtin that the host replaces", src: "tea = len('')", env: builtins.Environment{Names: []string{"len"}}},
		{name: "builtin that the host lacks", src: "tea = len('')", env: builtins.Environment{MissingCore: []string{"len"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			at := strings.LastIndex(tt.src, "tea")
			got, once, err := open(t, tt.src, tt.env).Variable(t.Context(), syntax.Span{Start: at, End: at + len("tea")})
			if err != nil {
				t.Fatal(err)
			}
			text := ""
			if got != nil {
				text = got.String()
			}
			if text != tt.want || once != tt.once {
				t.Errorf("type %q, once %v, want %q, %v", text, once, tt.want, tt.once)
			}
		})
	}
}

func TestVariableCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := open(t, "tea = [1]", builtins.Environment{}).Variable(ctx, syntax.Span{Start: 0, End: 3}); err == nil {
		t.Error("no error after the context ended")
	}
}
