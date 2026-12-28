package checker

import (
	"reflect"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"go.starlark.net/syntax"
)

func TestDefinitionSignature(t *testing.T) {
	f, err := syntax.Parse("test.star", "def f(a, b = 1, *, c, d = 2, **kw):\n  pass\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	got := definitionSignature(f.Stmts[0].(*syntax.DefStmt))
	want := builtins.Signature{Name: "f", Params: []builtins.Param{
		{Name: "a", Required: true}, {Name: "b"}, {Variadic: true},
		{Name: "c", Required: true}, {Name: "d"}, {Name: "kw", KWArgs: true},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestCheckArguments(t *testing.T) {
	sig := builtins.Signature{Name: "f", Params: []builtins.Param{
		{Name: "a", Required: true}, {Name: "b"}, {Variadic: true}, {Name: "c", Required: true},
	}}
	tests := []struct {
		src  string
		want []string
	}{
		{"f(1, c = 2)", nil},
		{"f(1, 2, 3, c = 4)", []string{"positional"}},
		{"f(1)", []string{"c"}},
		{"f()", []string{"a", "c"}},
		{"f(*xs)", []string{"c"}},
		{"f(**kw)", nil},
		{"f(1, typo = 2, **kw)", []string{"typo"}},
		{"f(1, c = 2, **kw)", nil},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			f, err := syntax.Parse("test.star", tt.src, 0)
			if err != nil {
				t.Fatal(err)
			}
			call := f.Stmts[0].(*syntax.ExprStmt).X.(*syntax.CallExpr)
			got := checkArguments(call, "f", sig)
			if len(got) != len(tt.want) {
				t.Fatalf("got %#v, want messages containing %v", got, tt.want)
			}
			for i, d := range got {
				if d.Code != "call-arguments" || d.Severity != SeverityError || !strings.Contains(d.Message, "f") || !strings.Contains(d.Message, tt.want[i]) || !ValidRange(d.Pos, d.End) {
					t.Errorf("diagnostic %d: %#v", i, d)
				}
			}
		})
	}
}

func TestCheckArgumentsVariadics(t *testing.T) {
	f, err := syntax.Parse("test.star", "f(1, 2, extra = 3)", 0)
	if err != nil {
		t.Fatal(err)
	}
	call := f.Stmts[0].(*syntax.ExprStmt).X.(*syntax.CallExpr)
	sig := builtins.Signature{Params: []builtins.Param{{Name: "args", Variadic: true}, {Name: "kw", KWArgs: true}}}
	if got := checkArguments(call, "f", sig); len(got) != 0 {
		t.Fatalf("got %#v", got)
	}
}

func TestDefinitionSignatureTyped(t *testing.T) {
	opts := syntax.FileOptions{Types: syntax.TypesParseOnly}
	f, err := opts.Parse("test.star", "def f(a: int, b: str = \"x\", *args: int, c: str, **kw: int): pass\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	sig := definitionSignature(f.Stmts[0].(*syntax.DefStmt))
	want := []builtins.Param{{Name: "a", Required: true}, {Name: "b"}, {Name: "args", Variadic: true}, {Name: "c", Required: true}, {Name: "kw", KWArgs: true}}
	if !reflect.DeepEqual(sig.Params, want) {
		t.Fatalf("got %#v, want %#v", sig.Params, want)
	}
}
