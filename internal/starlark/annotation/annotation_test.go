package annotation_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/annotation/annotationtest"
)

var opts = &syntax.FileOptions{Set: true}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		types     []string // the source text of each type
	}{
		{"parameter", "def f(x: int): pass\n", []string{"int"}},
		{"all parameters", "def f(a: A, b: B = 1, *c: C, d, e = 2, **f: F): pass\n", []string{"A", "B", "C", "F"}},
		{"result", "def f() -> int: pass\n", []string{"int"}},
		{"no spaces", "def f(a:A=1)->B:pass\n", []string{"A", "B"}},
		{"trailing comma", "def f(\n    a: A,\n): pass\n", []string{"A"}},
		{"assignment", "x: int = 1\n", []string{"int"}},
		{"attribute and item", "a.b: int = 1\na[1:2][0]: str = 2\n", []string{"int", "str"}},
		{"generic", "def f(x: list[Provider]): pass\n", []string{"list[Provider]"}},
		{"union", "x: str | None = 1\n", []string{"str | None"}},
		{"callable", "x: typing.Callable[[int, str], None] = 1\n", []string{"typing.Callable[[int, str], None]"}},
		{"callable without parameters", "x: typing.Callable[[], str] = 1\n", []string{"typing.Callable[[], str]"}},
		{"ellipsis", "x: tuple[str, ...] = 1\ndef f(a: typing.Callable[..., str]): pass\n", []string{"tuple[str, ...]", "typing.Callable[..., str]"}},
		{"list as union", "x: [str, None] = 1\n", []string{"[str, None]"}},
		{"tuple", "def f() -> (int, str): pass\n", []string{"(int, str)"}},
		{"line breaks in brackets", "x: dict[\n    str,\n    int  # n: int = 1\n] = 1\ndef f() -> list[\n    int\n]: pass\n", nil},
		{"line break in parentheses", "def f(\n    x:\n    A |\nB): pass\n", nil},
		{"continuation", "x \\\n  : \\\n int \\\n = 1\n", []string{"int"}},
		{"one line", "def f(): x: int = 1; y: str = 2\nif a: z: int = 3\n", []string{"int", "str", "int"}},
		{"lambda default", "def f(a = lambda b, c = 1: b, d: int = lambda: 1, e = {1: 2}): pass\n", []string{"int"}},
		{"nested lambda default", "def f(a = lambda b = lambda c, d: c, e = 1: b, g: int = 1): pass\n", []string{"int"}},
		{"nested functions", "def f(a: A):\n    def g(b: B) -> C:\n        c: D = 1\n    return g\n", []string{"A", "B", "C", "D"}},
		{"wide characters", "def f(é: int, b = \"é\", c: str = 1): pass\n", []string{"int", "str"}},
		{"blocks", "if a:\n    x: A = 1\nelif b:\n    x: B = 1\nelse:\n    x: C = 1\nfor a in b:\n    x: D = 1\n", []string{"A", "B", "C", "D"}},
		{"wide types", "def f(a: é, b: list[é], c: int): pass\n", []string{"é", "list[é]", "int"}},
		{"nothing", "x = {a: b}\ny = lambda a: b\nz = a[b:c]\nfor a in b: c\nif lambda: a: b\n", nil},
	} {
		for _, crlf := range []bool{false, true} {
			src := tc.src
			if crlf {
				src = strings.ReplaceAll(src, "\n", "\r\n")
			}
			f, err := annotation.Parse(opts, "t.bzl", []byte(src), 0, annotation.Buck2)
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
				continue
			}
			if len(f.Invalid) > 0 {
				t.Errorf("%s: invalid: %v", tc.name, f.Invalid)
			}
			var types []string
			for _, typ := range f.Types {
				start, end := typ.Span()
				if _, ok := typ.(*syntax.Ident); ok || start.Line == end.Line {
					line := []rune(strings.Split(src, "\n")[start.Line-1])
					types = append(types, string(line[start.Col-1:spanEnd(typ, end)]))
				}
			}
			if tc.types != nil && !slices.Equal(types, tc.types) {
				t.Errorf("%s: types %q, want %q", tc.name, types, tc.types)
			}
			checkPositions(t, src, f.File)
			if tree := annotationtest.Dump(f.File); strings.Count(tree, "ExprStmt") < len(tc.types) {
				t.Errorf("%s: the tree lacks types: %s", tc.name, tree)
			}
		}
	}
}

// spanEnd returns the end of a type in its line. The span of an index expression
// stops in front of its bracket.
func spanEnd(typ syntax.Expr, end syntax.Position) int {
	switch typ := typ.(type) {
	case *syntax.IndexExpr:
		return int(typ.Rbrack.Col)
	case *syntax.BinaryExpr:
		_, end = typ.Y.Span()
		return spanEnd(typ.Y, end)
	}
	return int(end.Col) - 1
}

// checkPositions compares the position of every name with the source.
func checkPositions(t *testing.T, src string, f *syntax.File) {
	t.Helper()
	lines := strings.Split(src, "\n")
	syntax.Walk(f, func(n syntax.Node) bool {
		if _, ok := n.(*syntax.LoadStmt); ok {
			return false
		}
		if id, ok := n.(*syntax.Ident); ok {
			line := []rune(lines[id.NamePos.Line-1])
			at := int(id.NamePos.Col) - 1
			if at < 0 || at > len(line) || !strings.HasPrefix(string(line[at:]), id.Name) {
				t.Errorf("%s at %d:%d is not there in\n%s", id.Name, id.NamePos.Line, id.NamePos.Col, src)
			}
		}
		return true
	})
}

// The scanner of go.starlark.net ends a line at a lone carriage return too.
func TestParseLoneCarriageReturn(t *testing.T) {
	f, err := annotation.Parse(opts, "t.bzl", []byte("y = 1\rx: int = 1\r"), 0, annotation.Buck2)
	if err != nil || len(f.Types) != 1 || syntax.Start(f.Types[0]).String() != "t.bzl:2:4" {
		t.Errorf("got %v, %v", f, err)
	}
}

func TestParseErrors(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"x: int\n", "t.bzl:1:7: want '=' and a value after a type annotation"},
		{"def f(x: int str): pass\n", "t.bzl:1:17: invalid type annotation: got identifier"},
		{"x: int, str = 1, 2\n", "t.bzl:1:4: invalid type annotation: a tuple of types needs parentheses"},
		{"x: dict[a, b,] = 1\n", "t.bzl:1:13: invalid type annotation: unparenthesized tuple with trailing comma"},
		{"x: list[int]\n", "t.bzl:1:13: want '=' and a value after a type annotation"},
		{"x: list[ = 1\n", "t.bzl:1:10: invalid type annotation: got '=', want primary expression"},
		{"x: a....b = 1\n", ""},
		{"x: = 1\n", ""},
		{"def f(x:): pass\n", ""},
		{"def f() ->: pass\n", ""},
		{"def f(x: int:\n", ""},
		{"y = lambda x: int: 1\n", ""},
		{"x = 1: int\n", ""},
		{"x: int: str = 1\n", ""},
		// The first error counts, also when it is not in an annotation.
		{"y = = 1\nx: list[ = 1\n", "t.bzl:1:5: got '=', want primary expression"},
		{"x: int str = 1\ny = = 1\n", "t.bzl:1:11: invalid type annotation: got identifier"},
	} {
		_, err := annotation.Parse(opts, "t.bzl", []byte(tc.src), 0, annotation.Buck2)
		if err == nil || tc.want != "" && err.Error() != tc.want {
			t.Errorf("%q: got %v, want %s", tc.src, err, tc.want)
		}
	}
}

// Dots that touch something are not an ellipsis with a number or a name.
func TestParseDots(t *testing.T) {
	for _, rules := range []annotation.Rules{annotation.Buck2, annotation.Bazel} {
		for _, dots := range []string{"....", ".....", "......", "...5", "...5e1", "...e5", "5...", "1.5...", "0x1...", "a...", "...a", "..._", "...\"\"", "\"\"...", "...'a'", "r...", "...\u00e9"} {
			for _, format := range []string{"x: %s = 1\n", "x: a[%s] = 1\n", "def f(a: a[b, %s]): pass\n", "def f() -> %s: pass\n", "cast(%s, 1)\n", "cast(a[%s], 1)\n"} {
				src := fmt.Sprintf(format, dots)
				if f, err := annotation.Parse(opts, "t.bzl", []byte(src), 0, rules); err == nil {
					t.Errorf("rules %v: %q gives %v, want an error", rules, src, f.Types)
				}
			}
		}
		// These would be errors with a number for the dots too, but about a number
		// that is not in the source.
		for _, left := range []string{"a", "A", "Z", "_", "0x1", "\u00e9", "\"\"", "''"} {
			src := "x: " + left + "... = 1\n"
			if _, err := annotation.Parse(opts, "t.bzl", []byte(src), 0, rules); err == nil || strings.Contains(err.Error(), "float literal") {
				t.Errorf("rules %v: %q: got %v, want an error about the dots", rules, src, err)
			}
		}
		for _, src := range []string{"x: a[...] = 1\n", "x: a[..., b] = 1\n", "x: a[b,...] = 1\n", "x: a[ ... ] = 1\n"} {
			if _, err := annotation.Parse(opts, "t.bzl", []byte(src), 0, rules); err != nil {
				t.Errorf("rules %v: %q: %v", rules, src, err)
			}
		}
	}
}

func TestInvalidTypes(t *testing.T) {
	for _, tc := range []struct{ typ, want string }{
		{`"str"`, "1:4: a string is not allowed in a type annotation"},
		{`list["str"]`, "1:9: a string is not allowed in a type annotation"},
		{`b"str"`, "1:4: a string is not allowed in a type annotation"},
		{"1", "1:4: a number is not allowed in a type annotation"},
		{"0.0", "1:4: a number is not allowed in a type annotation"},
		{"tuple[..., 0.0]", "1:15: a number is not allowed in a type annotation"},
		{"field(int)", "1:4: a call is not allowed in a type annotation"},
		{"list[f(int)]", "1:9: a call is not allowed in a type annotation"},
		{"str or int", "1:4: the operator or is not allowed in a type annotation"},
		{"str.type", "1:4: .type is not allowed in a type annotation: write the name in front of it only"},
		{"Rec.type", "1:4: .type is not allowed in a type annotation: write the name in front of it only"},
		{"a[int].b", "1:4: want a name such as a or a.b in a type annotation"},
		{"a[int][str]", "1:4: want a name such as a or a.b in a type annotation"},
		{"dict[a, b, c]", "1:4: a type takes one or two arguments in brackets"},
		{"[]", "1:4: a list of less than two types is not allowed in a type annotation"},
		{"[int]", "1:4: a list of less than two types is not allowed in a type annotation"},
		{"list[[int]]", "1:9: a list of less than two types is not allowed in a type annotation"},
		{"{a: b}", "1:4: this expression is not allowed in a type annotation"},
		{"a[1:2]", "1:4: this expression is not allowed in a type annotation"},
		{"a if b else c", "1:4: this expression is not allowed in a type annotation"},
		{"lambda x: x", "1:4: this expression is not allowed in a type annotation"},
		{"not a", "1:4: this expression is not allowed in a type annotation"},
		{"[a for a in b]", "1:4: this expression is not allowed in a type annotation"},
	} {
		f, err := annotation.Parse(opts, "t.bzl", []byte("x: "+tc.typ+" = 1\n"), 0, annotation.Buck2)
		if err != nil {
			t.Errorf("%s: %v", tc.typ, err)
		} else if len(f.Invalid) != 1 || f.Invalid[0].Error() != "t.bzl:"+tc.want {
			t.Errorf("%s: got %v, want %s", tc.typ, f.Invalid, tc.want)
		}
	}
	for _, src := range []string{"x: int += 1\n", "x, y: int = 1, 2\n", "(x, y): int = 1, 2\n", "[x]: int = [1]\n"} {
		f, err := annotation.Parse(opts, "t.bzl", []byte(src), 0, annotation.Buck2)
		if err != nil || len(f.Invalid) != 1 || !strings.Contains(f.Invalid[0].Msg, "a type annotation is not allowed on") {
			t.Errorf("%q: got %v, %v", src, f, err)
		}
	}
}

// Every remaining character keeps its place, so that positions stay right.
func TestEraseKeepsPlaces(t *testing.T) {
	for seed := range uint64(300) {
		rules := annotation.Rules(seed / 2 % 2)
		src := annotationtest.New(seed, annotationtest.Options{Ellipsis: true, Comments: true, CRLF: seed%2 == 0, Bazel: rules == annotation.Bazel}).Source
		before := strings.Split(src, "\n")
		after := strings.Split(string(annotation.Erase([]byte(src), rules)), "\n")
		if len(before) != len(after) {
			t.Fatalf("seed %d: %d lines became %d", seed, len(before), len(after))
		}
		for i := range before {
			old, line := []rune(before[i]), []rune(after[i])
			for at, r := range line {
				if strings.HasPrefix(before[i], "type ") && at < len("pass") {
					continue // a type statement becomes "pass"
				}
				continuation := r == '\\' && strings.TrimRight(string(line[at:]), "\r") == `\`
				if r != ' ' && r != '\r' && !continuation && (at >= len(old) || old[at] != r) {
					t.Fatalf("seed %d: line %q became %q", seed, before[i], after[i])
				}
			}
		}
	}
}

func TestParseRandomPrograms(t *testing.T) {
	testRandomPrograms(t, annotation.Buck2)
	testRandomPrograms(t, annotation.Bazel)
}

func testRandomPrograms(t *testing.T, rules annotation.Rules) {
	t.Helper()
	for seed := range uint64(2000) {
		prog := annotationtest.New(seed, annotationtest.Options{Ellipsis: true, Comments: true, CRLF: seed%5 == 0, Bazel: rules == annotation.Bazel})
		plain, err := opts.Parse("t.bzl", prog.Plain, 0)
		if err != nil {
			t.Fatalf("seed %d: the generator wrote an invalid program: %v\n%s", seed, err, prog.Plain)
		}
		f, err := annotation.Parse(opts, "t.bzl", []byte(prog.Source), 0, rules)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, prog.Source)
		}
		if len(f.Invalid) > 0 {
			t.Fatalf("seed %d: %v\n%s", seed, f.Invalid, prog.Source)
		}
		var types []string
		for _, typ := range f.Types {
			types = append(types, annotationtest.Dump(typ))
		}
		if rules == annotation.Bazel { // the types of casts come last
			slices.Sort(types)
			slices.Sort(prog.Types)
		}
		if !slices.Equal(types, prog.Types) {
			t.Fatalf("seed %d: types\n%q, want\n%q\n%s", seed, types, prog.Types, prog.Source)
		}
		if got, want := annotationtest.Dump(f.File, f.Types...), annotationtest.Dump(plain); got != want {
			t.Fatalf("seed %d: got %s\nwant %s\n%s", seed, got, want, prog.Source)
		}
		checkPositions(t, prog.Source, f.File)
		if t.Failed() {
			t.FailNow()
		}
	}
}

// Any input gives an error or a tree with correct positions.
func FuzzParse(f *testing.F) {
	for seed := range uint64(20) {
		f.Add(annotationtest.New(seed, annotationtest.Options{Ellipsis: true, Comments: true, Bazel: seed%2 == 0}).Source)
	}
	for _, src := range []string{"def f(x: int\n", "x: ", "def f(a = lambda", "x: a[\r\n] = 1", "def f() -> \\", "x: \xff = 1", ")x: int = 1", "x:\ny\n", "\"\\"} {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		for _, rules := range []annotation.Rules{annotation.Buck2, annotation.Bazel} {
			tree, err := annotation.Parse(opts, "t.bzl", []byte(src), 0, rules)
			if err == nil && utf8.ValidString(src) && !strings.Contains(strings.ReplaceAll(src, "\r\n", ""), "\r") {
				checkPositions(t, src, tree.File)
			}
		}
	})
}

// Buck2 has "..." as a value. Bazel has it only in types.
func TestValueDots(t *testing.T) {
	const src = "x = 0.0\nT: type = tuple[str, ...]  # ...\ny = [\"...\", ...]\n"
	f, err := annotation.Parse(&syntax.FileOptions{}, "a.bzl", []byte(src), 0, annotation.Buck2)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	syntax.Walk(f.File, func(n syntax.Node) bool {
		if lit, ok := n.(*syntax.Literal); ok {
			got = append(got, fmt.Sprintf("%d:%d %s %v", lit.TokenPos.Line, lit.TokenPos.Col, lit.Raw, lit.Value))
		}
		return true
	})
	want := []string{"1:5 0.0 0", "2:22 ... <nil>", `3:6 "..." ...`, "3:13 ... <nil>"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := annotation.Parse(&syntax.FileOptions{}, "a.bzl", []byte("T = tuple[str, ...]\n"), 0, annotation.Bazel); err == nil {
		t.Error("Bazel accepts dots as a value")
	}
}

func TestPositionAtPastEndDoesNotHang(t *testing.T) {
	pos := annotation.PositionAt("a.bzl", []byte("x = 1\n"), 100)
	if pos.Line != 2 || pos.Col != 1 {
		t.Fatalf("PositionAt past EOF = %v, want a.bzl:2:1", pos)
	}
}

func TestRefuse_AnnotationErrors(t *testing.T) {
	plainOpts := &syntax.FileOptions{}

	// Plain parser stops at or right after the annotation colon/arrow.
	for _, tc := range []struct {
		name  string
		src   string
		files string
		want  string
	}{
		{"variable", "x: int = 1\n", "BUILD files", annotation.NotAllowed + " in BUILD files"},
		{"param", "def f(x: int): pass\n", "", annotation.NotAllowed + " in this file"},
		{"return", "def f() -> int: pass\n", ".star files", annotation.NotAllowed + " in .star files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := plainOpts.Parse("a.bzl", tc.src, 0)
			if err == nil {
				t.Fatalf("expected parse error for %q", tc.src)
			}
			got := annotation.Refuse("a.bzl", []byte(tc.src), err, tc.files)
			serr, ok := got.(syntax.Error)
			if !ok || serr.Msg != tc.want {
				t.Fatalf("Refuse() = %v, want syntax.Error with %q", got, tc.want)
			}
		})
	}

	// Non-annotation syntax errors and non-syntax errors must be returned unchanged.
	_, synErr := plainOpts.Parse("a.bzl", "x = = 1\ny: int = 2\n", 0)
	if got := annotation.Refuse("a.bzl", []byte("x = = 1\ny: int = 2\n"), synErr, "BUILD files"); got != synErr {
		t.Errorf("Refuse changed unrelated syntax error: got %v, want %v", got, synErr)
	}
	otherErr := fmt.Errorf("custom error")
	if got := annotation.Refuse("a.bzl", []byte("x: int = 1\n"), otherErr, "BUILD files"); got != otherErr {
		t.Errorf("Refuse changed non-syntax error: got %v, want %v", got, otherErr)
	}
}

func TestWritten_ReadAndTextFormatting(t *testing.T) {
	src := `def f[T](
    a: list[ str | None ],
    b: ( int , str ),
    c: { str : int } = {},
) -> dict[ str , list[ T ] ]:
    pass

x: int
y: str | int = "hi"
`
	f, err := annotation.Parse(opts, "t.bzl", []byte(src), 0, annotation.Bazel)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	w := annotation.Read("t.bzl", []byte(src), annotation.Bazel)

	def := f.Stmts[0].(*syntax.DefStmt)
	if got := w.TypeParameters(def.Def); got != "[T]" {
		t.Errorf("TypeParameters = %q, want %q", got, "[T]")
	}
	if got := w.Result(def.Def); got != "dict[str, list[T]]" {
		t.Errorf("Result = %q, want %q", got, "dict[str, list[T]]")
	}

	wantParams := []struct {
		name string
		typ  string
	}{
		{"a", "list[str | None]"},
		{"b", "(int, str)"},
		{"c", "{str : int}"},
	}
	for i, wp := range wantParams {
		var id *syntax.Ident
		switch p := def.Params[i].(type) {
		case *syntax.Ident:
			id = p
		case *syntax.BinaryExpr:
			id = p.X.(*syntax.Ident)
		}
		if got := w.Parameter(id.NamePos); got != wp.typ {
			t.Errorf("Parameter(%s) = %q, want %q", wp.name, got, wp.typ)
		}
	}

	// Bare declaration vs assigned variable.
	var declPos, assignPos syntax.Position
	for _, stmt := range f.Stmts[1:] {
		if a, ok := stmt.(*syntax.AssignStmt); ok {
			if id, ok := a.LHS.(*syntax.Ident); ok {
				start, _ := a.Span()
				if id.Name == "x" {
					declPos = start
				} else if id.Name == "y" {
					assignPos = start
				}
			}
		}
	}
	if got := w.Variable(declPos); got != "int" {
		t.Errorf("Variable(x) = %q, want %q", got, "int")
	}
	if !w.Declaration(declPos) {
		t.Error("Declaration(x) = false, want true")
	}
	if got := w.Variable(assignPos); got != "str | int" {
		t.Errorf("Variable(y) = %q, want %q", got, "str | int")
	}
	if w.Declaration(assignPos) {
		t.Error("Declaration(y) = true, want false")
	}
}
