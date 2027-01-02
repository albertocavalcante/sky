package types

import (
	"strings"
	"testing"
	"time"

	"github.com/bazel-contrib/buildtools/v10/build"
)

// parseExpr parses a Starlark expression string into an AST.
func parseExpr(t *testing.T, code string) build.Expr {
	t.Helper()
	// Wrap expression in an assignment to make it a valid statement
	wrapped := "_ = " + code
	file, err := build.ParseDefault("test.star", []byte(wrapped))
	if err != nil {
		t.Fatalf("Failed to parse expression %q: %v", code, err)
	}
	if len(file.Stmt) != 1 {
		t.Fatalf("Expected 1 statement, got %d", len(file.Stmt))
	}
	assign, ok := file.Stmt[0].(*build.AssignExpr)
	if !ok {
		t.Fatalf("Expected AssignExpr, got %T", file.Stmt[0])
	}
	return assign.RHS
}

// InferExprType infers without scope information: every builtin name is taken
// to refer to the builtin.
func InferExprType(expr build.Expr) TypeRef {
	return InferExprTypeInScope(expr, nil)
}

func TestInferExprType_Literals(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		// Integers
		{"42", "int"},
		{"0", "int"},
		{"-1", "int"},
		{"1000000", "int"},
		{"0x10", "int"},
		{"0o17", "int"},
		{"0b1010", "int"},

		// Floats
		{"3.14", "float"},
		{"0.0", "float"},
		{".5", "float"},
		{"1e10", "float"},
		{"1.5e-3", "float"},

		// Booleans
		{"True", "bool"},
		{"False", "bool"},

		// Strings
		{`"hello"`, "str"},
		{`'world'`, "str"},
		{`""`, "str"},
		{`'''multi\nline'''`, "str"},

		// None
		{"None", "None"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Lists(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"[]", "list"},
		{"[1]", "list[int]"},
		{"[1, 2, 3]", "list[int]"},
		{`["a", "b"]`, "list[str]"},
		{"[True, False]", "list[bool]"},
		{"[[1, 2], [3, 4]]", "list[list[int]]"},
		{`[{"a": 1}]`, "list[dict[str, int]]"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Dicts(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"{}", "dict"},
		{`{"a": 1}`, "dict[str, int]"},
		{`{"a": 1, "b": 2}`, "dict[str, int]"},
		{`{1: "a"}`, "dict[int, str]"},
		{`{"x": [1, 2]}`, "dict[str, list[int]]"},
		{`{"nested": {"inner": 1}}`, "dict[str, dict[str, int]]"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Tuples(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"()", "tuple"},
		{"(1,)", "tuple[int]"},
		{"(1, 2)", "tuple[int, int]"},
		{`(1, "a")`, "tuple[int, str]"},
		{`(1, "a", True)`, "tuple[int, str, bool]"},
		{"((1, 2), (3, 4))", "tuple[tuple[int, int], tuple[int, int]]"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Builtins(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"len(x)", "int"},
		{"str(42)", "str"},
		{"int(x)", "int"},
		{"bool(x)", "bool"},
		{"float(x)", "float"},
		{"range(10)", "range"},
		{"sorted(x)", "list[Unknown]"},
		{"reversed(x)", "list[Unknown]"},
		{"all(x)", "bool"},
		{"any(x)", "bool"},
		{"hasattr(x, y)", "bool"},
		{"type(x)", "str"},
		{"repr(x)", "str"},
		{"hash(x)", "int"},
		{"dir(x)", "list[str]"},
		{"print(x)", "None"},
		{"fail()", "None"},
		{"list()", "list[Unknown]"},
		{"dict()", "dict[Unknown, Unknown]"},
		{"tuple()", "tuple"},
		{"abs(x)", "Unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_BinaryOps(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		// Arithmetic
		{"1 + 2", "int"},
		{"1 - 2", "int"},
		{"2 * 3", "int"},
		{"10 // 3", "int"},
		{"10 % 3", "int"},
		{"1.0 + 2", "float"},
		{"1 + 2.0", "float"},
		{"10 / 3", "float"},

		// String concatenation
		{`"a" + "b"`, "str"},

		// String repetition
		{`"a" * 3`, "str"},

		// List concatenation
		{"[1] + [2]", "list[int]"},

		// Comparison
		{"1 == 2", "bool"},
		{"1 != 2", "bool"},
		{"1 < 2", "bool"},
		{"1 > 2", "bool"},
		{"1 <= 2", "bool"},
		{"1 >= 2", "bool"},
		{"1 in [1, 2]", "bool"},
		{"1 not in [1, 2]", "bool"},

		// Logical
		{"True and False", "bool"},
		{"True or False", "bool"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_UnaryOps(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"not True", "bool"},
		{"not False", "bool"},
		{"-1", "int"},
		{"+1", "int"},
		{"-1.5", "float"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Indexing(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{`"hello"[0]`, "str"},
		{"[1, 2, 3][0]", "int"},
		{`{"a": 1}["a"]`, "int"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Slicing(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{`"hello"[0:2]`, "str"},
		{`"hello"[:]`, "str"},
		{"[1, 2, 3][0:2]", "list[int]"},
		{"[1, 2, 3][1:]", "list[int]"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Comprehensions(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"[x for x in []]", "list[Unknown]"},
		{"[x for x in [1, 2, 3]]", "list[Unknown]"}, // x is unknown without scope
		{"[1 for _ in [1, 2, 3]]", "list[int]"},     // literal in body
		{`{k: v for k, v in {}}`, "dict[Unknown, Unknown]"},
		{`{k: 1 for k in []}`, "dict[Unknown, int]"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Conditional(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"1 if True else 2", "int"},
		{`"a" if True else "b"`, "str"},
		{`1 if True else "a"`, "int | str"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			expr := parseExpr(t, tt.code)
			got := InferExprType(expr)
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestBuiltinReturnType(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"len", "int"},
		{"str", "str"},
		{"int", "int"},
		{"bool", "bool"},
		{"float", "float"},
		{"list", "list[Unknown]"},
		{"dict", "dict[Unknown, Unknown]"},
		{"range", "range"},
		{"sorted", "list[Unknown]"},
		{"all", "bool"},
		{"any", "bool"},
		{"print", "None"},
		{"fail", "None"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuiltinReturnType(tt.name)
			if got == nil {
				t.Fatalf("BuiltinReturnType(%q) = nil", tt.name)
			}
			if got.String() != tt.want {
				t.Errorf("BuiltinReturnType(%q) = %q, want %q", tt.name, got.String(), tt.want)
			}
		})
	}
}

func TestBuiltinReturnType_Unknown(t *testing.T) {
	got := BuiltinReturnType("not_a_builtin")
	if got != nil {
		t.Errorf("BuiltinReturnType(\"not_a_builtin\") = %v, want nil", got)
	}
}

func TestBuiltinReturnType_Membership(t *testing.T) {
	tests := []struct {
		name    string
		builtin bool
	}{
		{"len", true},
		{"str", true},
		{"int", true},
		{"print", true},
		{"bytes", true},
		{"not_a_builtin", false},
		{"MyFunc", false},
		{"bin", false},
		{"hex", false},
		{"oct", false},
		{"sum", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BuiltinReturnType(tt.name) != nil; got != tt.builtin {
				t.Errorf("BuiltinReturnType(%q) != nil is %v, want %v", tt.name, got, tt.builtin)
			}
		})
	}
}

func TestInferExprType_ConversionCalls(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{`list({"a": 1})`, "list[str]"},
		{`set({"a": 1})`, "set[str]"},
		{`list([1, 2])`, "list[int]"},
		{`tuple([1, 2])`, "tuple"},
		{`tuple((1, "a"))`, Tuple(Int(), Str()).String()},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			got := InferExprType(parseExpr(t, tt.code))
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestIssue214InferenceRegressions(t *testing.T) {
	cases := []struct {
		expr string
		want TypeRef
	}{
		{"(1 + 2)", Int()}, {`[1, "x"]`, List(Union(Int(), Str()))},
		{`{"a": 1, "b": "s"}`, Dict(Str(), Union(Int(), Str()))},
		{`{"a": 1}.setdefault("x", "s")`, Union(Int(), Str())},
		{`{"a": 1}.popitem()`, Tuple(Str(), Int())},
		{`{"a": 1}.get("x", "s")`, Union(Int(), Str())},
		{`{"a": 1}.pop("x", "s")`, Union(Int(), Str())},
		{`struct().keys()`, Unknown()}, {`struct().append(1)`, Unknown()},
		{`[] + [1]`, List(Int())}, {`[1] + ["x"]`, List(Union(Int(), Str()))},
		{`"%s" % 1`, Str()}, {`3 * "ab"`, Str()}, {`3 * [1]`, List(Int())},
		{`(1, "a")[0]`, Int()}, {`(1, "a")[1]`, Str()}, {`(1, "a")[-1]`, Str()}, {`(1, "a")[3]`, Unknown()},
		{`set([1])[0]`, Unknown()},
		{`set([1]) | set(["x"])`, Set(Union(Int(), Str()))},
		{`set([1]) & set(["x"])`, Set(Union(Int(), Str()))},
		{`set([1]) ^ set(["x"])`, Set(Union(Int(), Str()))},
		{`set([1]) - set([2])`, Set(Int())},
		{`{"x": 1} | {1: "x"}`, Dict(Union(Str(), Int()), Union(Int(), Str()))},
		{`(1,) + ("x",)`, Tuple(Int(), Str())}, {`(1,) * 3`, Tuple(Int(), Int(), Int())}, {`2 * (1, "a")`, Tuple(Int(), Str(), Int(), Str())}, {`(1,) * 1025`, Unknown()}, {`((1,) * 2 + ("x",))[0]`, Int()}, {`(tuple([1, 2]) + ("x",))[0]`, Unknown()},
		{`unknown.keys()`, Unknown()}, {`[1].pop()`, Int()},
		{`{"a": 1}.get("a")`, Union(Int(), None())},
		{`{"a": 1}.pop("a")`, Int()}, {`bin(1)`, Unknown()}, {`bytes()`, Bytes()},
	}
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			if got := InferExprType(parseExpr(t, tc.expr)); !got.Equal(tc.want) {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestIssue214SetLiteralAndReturnTypeCopy(t *testing.T) {
	expr := &build.SetExpr{List: []build.Expr{parseExpr(t, "1"), parseExpr(t, `"x"`)}}
	if got, want := InferExprType(expr), Set(Union(Int(), Str())); !got.Equal(want) {
		t.Errorf("set = %s, want %s", got, want)
	}
	first := BuiltinReturnType("sorted")
	first.(*NamedType).Args[0] = Str()
	second := BuiltinReturnType("sorted")
	if !second.Equal(List(Unknown())) {
		t.Errorf("return type shared: %s", second)
	}
}

func TestInferExprType_EmptyContainerUnions(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"[]", "list"},
		{"{}", "dict"},
		{`{"a": []}`, "dict[str, list]"},
		{"[] if True else [1]", "list[int]"},
		{"[1] if True else []", "list[int]"},
		{"[[], [1]]", "list[list[int]]"},
		{"[] + [1]", "list[int]"},
		{`{} if True else {"a": 1}`, "dict[str, int]"},
		{`[] if True else {"a": 1}`, "list | dict[str, int]"},
		{"[foo()] if cond else [1]", "list[Unknown] | list[int]"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			got := InferExprType(parseExpr(t, tt.code))
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

// The Starlark spec makes range its own immutable sequence type: it has a
// length, indexes, slices and iterates, but has no methods, "+" or "*".
func TestInferExprType_Range(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"range(1, 10, 2)", "range"},
		{"len(range(3))", "int"},
		{"range(3)[0]", "int"},
		{"range(3)[-1]", "int"},
		{"range(3)[1:]", "range"},
		{"1 in range(3)", "bool"},
		{"list(range(3))", "list[int]"},
		{"set(range(3))", "set[int]"},
		{"depset(range(3))", "depset[int]"},
		{"range(3) + range(3)", "Unknown"},
		{"range(3) + [1]", "Unknown"},
		{"range(3) * 2", "Unknown"},
		{"range(3).append(1)", "Unknown"},
		{"range(3).index(1)", "Unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			got := InferExprType(parseExpr(t, tt.code))
			if got.String() != tt.want {
				t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got.String(), tt.want)
			}
		})
	}
}

func TestInferExprType_Regressions(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{"0xDEADBEEF", "int"},
		{"0x1e", "int"},
		{"0b101", "int"},
		{"1e3", "float"},
		{"1.5", "float"},
		{"-x", "Unknown"},
		{`+"s"`, "Unknown"},
		{"-1.5", "float"},
		{"abs(-1.5)", "float"},
		{"abs(-1)", "int"},
		{"abs(x - 1.5)", "Unknown"},
		{`abs("s")`, "Unknown"},
		{"abs()", "Unknown"},
		{"abs(1, 2)", "Unknown"},
		{"list([1, 2])", "list[int]"},
		{`set(["a"])`, "set[str]"},
		{"x.pop()", "Unknown"},
		{"[1, 2].pop()", "int"},
	}

	for _, tt := range tests {
		got := InferExprType(parseExpr(t, tt.code)).String()
		if got != tt.want {
			t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got, tt.want)
		}
	}
}

// TestInferDictKeywordCharacterization pins dict() calls whose result is the
// same with and without the all-keyword-values union (#89). They do NOT prove
// the fix; TestInferDictKeywordUnion does.
func TestInferDictKeywordCharacterization(t *testing.T) {
	tests := []struct{ code, want string }{
		{"dict(a=1)", "dict[str, int]"},
		{"dict(a=1, b=2)", "dict[str, int]"},
		{"dict(a=x, b=1)", "dict[str, Unknown]"},
	}

	for _, tt := range tests {
		got := InferExprType(parseExpr(t, tt.code)).String()
		if got != tt.want {
			t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got, tt.want)
		}
	}
}

// TestInferDictKeywordUnion holds the cases that fail when dict() inference
// only looks at the first keyword argument: a later keyword changes the result.
func TestInferDictKeywordUnion(t *testing.T) {
	tests := []struct{ code, want string }{
		{`dict(a=1, b="s")`, "dict[str, int | str]"},
		{`dict(a=1, b="s")["b"]`, "int | str"},
		{`dict(a=1, b=2, c="s")`, "dict[str, int | str]"},
		{"dict(a=1, b=None)", "dict[str, int | None]"},
		{"dict(a=1, b=x)", "dict[str, Unknown]"},
		{"dict(a=1, b=2, c=x)", "dict[str, Unknown]"},
		{`dict(a=1, b=x, c="s")`, "dict[str, Unknown]"},
		{`dict(a=[1], b=[2], c="s")`, "dict[str, list[int] | str]"},
	}

	for _, tt := range tests {
		got := InferExprType(parseExpr(t, tt.code)).String()
		if got != tt.want {
			t.Errorf("InferExprType(%q) = %q, want %q", tt.code, got, tt.want)
		}
	}
}

// TestInferNestedDictLatency guards the cost of Union over deeply nested dict
// types: deduplication must not re-render the whole subtree at every level.
// Before the fix 1,600 levels took about 7 s (9.5 ms before #89).
func TestInferNestedDictLatency(t *testing.T) {
	const depth = 1600
	code := strings.Repeat("dict(a=1, b=", depth) + "2" + strings.Repeat(")", depth)
	expr := parseExpr(t, code)

	done := make(chan TypeRef, 1)
	start := time.Now()
	go func() {
		done <- InferExprType(expr)
	}()

	select {
	case got := <-done:
		t.Logf("inferred %d nested dicts in %v", depth, time.Since(start))
		d, ok := got.(*NamedType)
		if !ok || d.Name != "dict" {
			t.Fatalf("outermost type = %v, want a dict", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("InferExprType on %d nested dict() calls did not finish within 3s", depth)
	}
}

func TestInferSliceTupleUnspecialized(t *testing.T) {
	for _, code := range []string{"(1, 2)[:]", "tuple((1, 2)[:])"} {
		got := InferExprType(parseExpr(t, code)).String()
		if got == "tuple[Unknown]" {
			t.Errorf("InferExprType(%q) = %q, invented singleton tuple", code, got)
		}
	}
}
