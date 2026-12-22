package types

import (
	"testing"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// inferResult parses src and infers the right-hand side of "result = ..." in
// the scope that contains it: the file, or the body of a function.
func inferResult(t *testing.T, src string) TypeRef {
	t.Helper()
	file, err := build.ParseDefault("test.star", []byte(src))
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	var find func(stmts []build.Expr, scope *Scope) TypeRef
	find = func(stmts []build.Expr, scope *Scope) TypeRef {
		for _, stmt := range stmts {
			switch stmt := stmt.(type) {
			case *build.AssignExpr:
				if id, ok := stmt.LHS.(*build.Ident); ok && id.Name == "result" {
					return InferExprTypeInScope(stmt.RHS, scope)
				}
			case *build.DefStmt:
				if got := find(stmt.Body, scope.NewFunctionScope(stmt)); got != nil {
					return got
				}
			}
		}
		return nil
	}
	got := find(file.Stmt, NewModuleScope(file.Stmt))
	if got == nil {
		t.Fatalf("no result assignment in %q", src)
	}
	return got
}

func TestInferExprTypeInScope_ShadowedBuiltins(t *testing.T) {
	tests := []struct {
		name, src, want string
	}{
		{"not shadowed", "result = len(1)\n", "int"},
		{"def", "def len(x):\n    return \"s\"\nresult = len(1)\n", "Unknown"},
		{"def after use", "result = len(1)\ndef len(x):\n    return \"s\"\n", "Unknown"},
		{"assignment", "len = f\nresult = len(1)\n", "Unknown"},
		{"tuple target", "(a, len) = f()\nresult = len(1)\n", "Unknown"},
		{"list target", "[a, len] = f()\nresult = len(1)\n", "Unknown"},
		{"load", "load(\"//a:b.bzl\", \"len\")\nresult = len(1)\n", "Unknown"},
		{"load alias", "load(\"//a:b.bzl\", len = \"size\")\nresult = len(1)\n", "Unknown"},
		{"load of a renamed builtin name", "load(\"//a:b.bzl\", size = \"len\")\nresult = len(1)\n", "int"},
		{"for variable", "for len in fs:\n    pass\nresult = len(1)\n", "Unknown"},
		{"for body", "for f in fs:\n    len = f\nresult = len(1)\n", "Unknown"},
		{"if branch", "if c:\n    len = f\nresult = len(1)\n", "Unknown"},
		{"else branch", "if c:\n    pass\nelse:\n    len = f\nresult = len(1)\n", "Unknown"},
		{"attribute target binds nothing", "len.x = f\nresult = len(1)\n", "int"},
		{"index target binds nothing", "len[0] = f\nresult = len(1)\n", "int"},

		{"parameter", "def g(len):\n    result = len(1)\n", "Unknown"},
		{"default parameter", "def g(len = f):\n    result = len(1)\n", "Unknown"},
		{"args parameter", "def g(*len):\n    result = len(1)\n", "Unknown"},
		{"kwargs parameter", "def g(**len):\n    result = len(1)\n", "Unknown"},
		{"bare star parameter", "def g(*, a):\n    result = len(1)\n", "int"},
		{"function local", "def g():\n    len = f\n    result = len(1)\n", "Unknown"},
		{"module binding in function", "len = f\ndef g():\n    result = len(1)\n", "Unknown"},
		{"enclosing function", "def h(len):\n    def g():\n        result = len(1)\n", "Unknown"},
		{"other function's local", "def h():\n    len = f\ndef g():\n    result = len(1)\n", "int"},
		{"other function's parameter", "def h(len):\n    pass\nresult = len(1)\n", "int"},

		{"list comprehension variable", "result = [len(1) for len in fs]\n", "list[Unknown]"},
		{"dict comprehension variable", "result = {1: len(1) for len in fs}\n", "dict[int, Unknown]"},
		{"second comprehension clause", "result = [len(1) for f in fs for len in f]\n", "list[Unknown]"},
		{"comprehension variable stays inside", "y = [len for len in fs]\nresult = len(1)\n", "int"},

		{"argument-dependent builtin", "list = f\nresult = list([1])\n", "Unknown"},
		{"struct", "struct = f\nresult = struct(a = 1)\n", "Unknown"},
		{"nested in an operation", "len = f\nresult = len(1) + 1\n", "Unknown"},
		{"nested in a list", "len = f\nresult = [len(1)]\n", "list[Unknown]"},
		{"method of a shadowed call", "str = f\nresult = str(1).upper()\n", "Unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := inferResult(t, tt.src).String(); got != tt.want {
				t.Errorf("inferred %q, want %q for:\n%s", got, tt.want, tt.src)
			}
		})
	}
}
