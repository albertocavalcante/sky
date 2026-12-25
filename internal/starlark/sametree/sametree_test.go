package sametree_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/sametree"
)

func parse(t *testing.T, src string) *syntax.File {
	t.Helper()
	f, err := (&syntax.FileOptions{}).Parse("x.star", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// same reports whether a and b have the same text, and checks that Equal agrees.
func same(t *testing.T, a, b []syntax.Stmt, opts sametree.Options) bool {
	t.Helper()
	want := sametree.Dump(a, opts) == sametree.Dump(b, opts)
	if sametree.Equal(a, b, opts) != want || sametree.Equal(b, a, opts) != want {
		t.Errorf("Equal is not %v, as for the texts\n%s\n%s", want, sametree.Dump(a, opts), sametree.Dump(b, opts))
	}
	if !sametree.Equal(a, a, opts) || !sametree.Equal(b, b, opts) {
		t.Errorf("a tree is not equal to itself\n%s\n%s", sametree.Dump(a, opts), sametree.Dump(b, opts))
	}
	return want
}

func TestDump(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		same          bool
	}{
		{"x = ((1) + 0x10)  # c", "\n\nx = 1 + 16", true},
		{"x = 'a'", "x = \"\\x61\"", true},
		{"x = '''a\r\nb'''\r\n", "x = 'a\\nb'\n", true},
		{"x = '''a \\\r\n b'''\r\n", "x = 'a  b'\n", true},
		{"x = .5E+3", "x = 500.0", true},
		{"if a: b(); c()\nelse:\n  if d: e()\n", "if a:\n  b()\n  c()\nelif d:\n  e()\n", true},
		{"def f(): 'a'; return 1", "def f():\n  'a'\n  return 1", true},
		{"d[1, 2]", "d[2, 1]", false},
		{"x = 1 - 2", "x = 1 + 2", false},
		{"x = (a + b) * c", "x = a + b * c", false},
		{"x = not (not a in b)", "x = (not not a) in b", false},
		{"x = 1", "x = 1.0", false},
		{"x = 100000000000000000000", "x = 100000000000000000001", false},
		{"x = 'a'", "x = b'a'", false},
		{"x = 'a  b'", "x = 'a b'", false},
		{"x = (1,)", "x = 1", false},
		{"x = [i for i in a if b if c]", "x = [i for i in a if c if b]", false},
		{"x = lambda a: a", "x = lambda b: a", false},
		{"f(a = 1)", "f(b = 1)", false},
		{"f(b = g(), a = h())", "f(a = h(), b = g())", false},
		{"f(*a)", "f(**a)", false},
		{"f(*a)", "f(a)", false},
		{"def f(*, a): pass", "def f(a): pass", false},
		{"x = {1: 0, 2: 0}", "x = {2: 0, 1: 0}", false},
		{"x = 1", "x = 1\npass", false},
		{"x = 1", "", false},
		{"if a:\n  b()\n  c()", "if a:\n  b()\nc()", false},
		{"load('a', 'b')", "load('a', 'c')", false},
		{"load('a', 'b')\nx = 1", "x = 1\nload('a', 'b')", false},
		{"load('a', 'b')\nload('a', 'c')", "load('a', 'b', 'c')", false},
	} {
		before, after := parse(t, tc.before).Stmts, parse(t, tc.after).Stmts
		if same(t, before, after, sametree.Options{}) != tc.same {
			t.Errorf("%q and %q: want same %v", tc.before, tc.after, tc.same)
		}
	}
}

func TestIgnoreStringStatementSpace(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		same          bool
	}{
		{"'''a\n  b'''", "'''a\n    b'''", true},
		{"def f():\n  '''a \\\n  b'''", "def f():\n    '''a \\\n    b'''", true},
		{"def f():\n  g()\n  '''a\n  b'''\n  g()", "def f():\n    g()\n    '''a\n    b'''\n    g()", true},
		{"'''a\\\nb'''", "'''a\\\n    b'''", true},
		{"'a\\n\\tb'", "'a b'", true},
		{"('a  b')", "'a b'", true},
		{"'a b'", "'a c'", false},
		{"'a b'", "b'a b'", false},
		{"b'a  b'", "b'a b'", false},
		{"'a'", "pass", false},
		{"'a'\n'b'", "'ab'", false},
		{"x = '''a\n  b'''", "x = '''a\n    b'''", false},
		{"def f(): return 'a  b'", "def f(): return 'a b'", false},
		{"f('a  b')", "f('a b')", false},
		{"'a  b' % c", "'a b' % c", false},
	} {
		before, after := parse(t, tc.before).Stmts, parse(t, tc.after).Stmts
		loose := sametree.Options{IgnoreStringStatementSpace: true}
		if got := same(t, before, after, loose); got != tc.same {
			t.Errorf("%q and %q: same is %v", tc.before, tc.after, got)
		}
		if same(t, before, after, sametree.Options{}) {
			t.Errorf("%q and %q: same without the option", tc.before, tc.after)
		}
	}
}

// Each pair of programs differs only in one field of one kind of node.
var fieldPairs = map[string][2]string{
	"AssignStmt.Op":         {"x = 1", "x += 1"},
	"AssignStmt.LHS":        {"x = 1", "y = 1"},
	"AssignStmt.RHS":        {"x = 1", "x = 2"},
	"DefStmt.Name":          {"def f(): pass", "def g(): pass"},
	"DefStmt.Params":        {"def f(a): pass", "def f(b): pass"},
	"DefStmt.ReturnType":    {"def f() -> a: pass", "def f(): pass"},
	"DefStmt.Body":          {"def f(): pass", "def f(): g()"},
	"TypeExpr.Expr":         {"def f() -> a: pass", "def f() -> b: pass"},
	"TypedParam.Name":       {"def f(a: c): pass", "def f(b: c): pass"},
	"TypedParam.Type":       {"def f(a: b): pass", "def f(a: c): pass"},
	"TypedParam.Default":    {"def f(a: b = 1): pass", "def f(a: b): pass"},
	"ExprStmt.X":            {"a", "b"},
	"IfStmt.Cond":           {"if a: pass", "if b: pass"},
	"IfStmt.True":           {"if a: pass", "if a: b()"},
	"IfStmt.False":          {"if a: pass", "if a: pass\nelse: pass"},
	"LoadStmt.Module":       {"load('a', 'b')", "load('c', 'b')"},
	"LoadStmt.From":         {"load('a', b = 'c')", "load('a', b = 'd')"},
	"LoadStmt.To":           {"load('a', b = 'c')", "load('a', d = 'c')"},
	"BranchStmt.Token":      {"for a in b: break", "for a in b: continue"},
	"ReturnStmt.Result":     {"def f(): return a", "def f(): return"},
	"Ident.Name":            {"a", "b"},
	"Literal.Token":         {"'a'", "b'a'"},
	"Literal.Value":         {"'a'", "'b'"},
	"ParenExpr.X":           {"(a)", "(b)"},
	"CallExpr.Fn":           {"f()", "g()"},
	"CallExpr.Args":         {"f(a)", "f()"},
	"DotExpr.X":             {"a.b", "c.b"},
	"DotExpr.Name":          {"a.b", "a.c"},
	"Comprehension.Body":    {"[a for a in b]", "[c for a in b]"},
	"Comprehension.Clauses": {"[a for a in b]", "[a for a in b if c]"},
	"ForStmt.Vars":          {"for a in b: pass", "for c in b: pass"},
	"ForStmt.X":             {"for a in b: pass", "for a in c: pass"},
	"ForStmt.Body":          {"for a in b: pass", "for a in b: c()"},
	"WhileStmt.Cond":        {"while a: pass", "while b: pass"},
	"WhileStmt.Body":        {"while a: pass", "while a: b()"},
	"ForClause.Vars":        {"[a for a in b]", "[a for c in b]"},
	"ForClause.X":           {"[a for a in b]", "[a for a in c]"},
	"IfClause.Cond":         {"[a for a in b if c]", "[a for a in b if d]"},
	"DictExpr.List":         {"{a: b}", "{}"},
	"DictEntry.Key":         {"{a: b}", "{c: b}"},
	"DictEntry.Value":       {"{a: b}", "{a: c}"},
	"LambdaExpr.Params":     {"lambda a: c", "lambda b: c"},
	"LambdaExpr.Body":       {"lambda a: b", "lambda a: c"},
	"ListExpr.List":         {"[a]", "[]"},
	"CondExpr.Cond":         {"a if b else c", "a if d else c"},
	"CondExpr.True":         {"a if b else c", "d if b else c"},
	"CondExpr.False":        {"a if b else c", "a if b else d"},
	"TupleExpr.List":        {"(a,)", "()"},
	"UnaryExpr.Op":          {"-a", "+a"},
	"UnaryExpr.X":           {"-a", "-b"},
	"BinaryExpr.X":          {"a + b", "c + b"},
	"BinaryExpr.Op":         {"a + b", "a - b"},
	"BinaryExpr.Y":          {"a + b", "a + c"},
	"SliceExpr.X":           {"a[b:c:d]", "e[b:c:d]"},
	"SliceExpr.Lo":          {"a[b:c:d]", "a[:c:d]"},
	"SliceExpr.Hi":          {"a[b:c:d]", "a[b::d]"},
	"SliceExpr.Step":        {"a[b:c:d]", "a[b:c]"},
	"IndexExpr.X":           {"a[b]", "c[b]"},
	"IndexExpr.Y":           {"a[b]", "a[c]"},
}

func TestDumpFields(t *testing.T) {
	// No two programs differ only here: the parser has no {a for a in b}.
	list, dict := &syntax.Comprehension{}, &syntax.Comprehension{Curly: true}
	if same(t, []syntax.Stmt{&syntax.ExprStmt{X: list}}, []syntax.Stmt{&syntax.ExprStmt{X: dict}}, sametree.Options{}) {
		t.Error("Comprehension.Curly makes no difference")
	}
	// The others say nothing about the program.
	exceptions := map[string]bool{"Literal.Raw": true, "Ident.Binding": true, "DefStmt.Function": true, "LambdaExpr.Function": true, "Comprehension.Curly": true}
	opts := syntax.FileOptions{Set: true, While: true, TopLevelControl: true, Types: syntax.TypesParseOnly}
	fields := map[string]bool{}
	for name, pair := range fieldPairs {
		typeName, fieldName, _ := strings.Cut(name, ".")
		var files [2]*syntax.File
		var nodes [2][]reflect.Value // those with the field
		for i, src := range pair {
			f, err := opts.Parse("x.star", src, 0)
			if err != nil {
				t.Fatal(err)
			}
			files[i] = f
			syntax.Walk(f, func(n syntax.Node) bool {
				if n == nil {
					return true
				}
				node := reflect.ValueOf(n).Elem()
				for field := range node.Type().Fields() {
					if field.IsExported() && field.Type != reflect.TypeFor[syntax.Position]() && node.Type().Name() != "File" {
						fields[node.Type().Name()+"."+field.Name] = true
					}
				}
				if node.Type().Name() == typeName {
					nodes[i] = append(nodes[i], node)
				}
				return true
			})
		}
		if same(t, files[0].Stmts, files[1].Stmts, sametree.Options{}) {
			t.Errorf("%s: %q and %q have the same tree", name, pair[0], pair[1])
		}
		for _, node := range slices.Concat(nodes[0], nodes[1]) {
			node.FieldByName(fieldName).SetZero()
		}
		if !same(t, files[0].Stmts, files[1].Stmts, sametree.Options{}) {
			t.Errorf("%s: %q and %q differ in more than this field", name, pair[0], pair[1])
		}
	}
	for field := range fields {
		if _, ok := fieldPairs[field]; !ok && !exceptions[field] {
			t.Errorf("%s has no pair of programs", field)
		}
	}
	for field := range fieldPairs {
		if !fields[field] {
			t.Errorf("%s is not a field of a parsed node", field)
		}
	}
}

// Each program is compared with all others, so that the two trees can also differ in the
// type of a node or in the number of its children.
func TestEqualAllPairs(t *testing.T) {
	opts := syntax.FileOptions{
		Set:             true,
		While:           true,
		TopLevelControl: true,
		Types:           syntax.TypesParseOnly,
	}
	programs := []string{
		"", "'a b'", "('a  b')", "b'a b'", "'ab'; c", "pass", "x = 1.0", "x = 0x1", "x = 16", "x = 0x10",
		"x = 100000000000000000000", "x = 0x56bc75e2d63100000", "x = 100000000000000000001", "a[:]", "a[::]", "a[b:]",
		"((a))", "(((b)))", "load('a', 'b', 'c')", "load('a', b = 'b', d = 'c')",
	}
	for _, pair := range fieldPairs {
		programs = append(programs, pair[0], pair[1])
	}
	slices.Sort(programs)
	programs = slices.Compact(programs)
	var trees [][]syntax.Stmt
	for _, src := range programs {
		f, err := opts.Parse("x.star", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		trees = append(trees, f.Stmts)
	}
	for _, opts := range []sametree.Options{{}, {IgnoreStringStatementSpace: true}} {
		for i, a := range trees {
			for _, b := range trees[i:] {
				same(t, a, b, opts)
			}
		}
	}
}

type unknownStmt struct{ syntax.Stmt }

type unknownExpr struct{ syntax.Expr }

// The parser returns none of these trees. Equal must not take them for equal.
func TestEqualUnknown(t *testing.T) {
	name, module := &syntax.Ident{Name: "a"}, &syntax.Literal{Token: syntax.STRING, Value: "a"}
	expr := func(x syntax.Expr) syntax.Stmt { return &syntax.ExprStmt{X: x} }
	clause := func(n syntax.Node) syntax.Stmt {
		return expr(&syntax.Comprehension{Body: name, Clauses: []syntax.Node{n}})
	}
	for _, tc := range []struct {
		what string
		a, b syntax.Stmt
	}{
		{"statement", unknownStmt{expr(name)}, unknownStmt{expr(module)}},
		{"expression", expr(unknownExpr{name}), expr(unknownExpr{module})},
		{"clause", clause(name), clause(module)},
		{"no name", expr(&syntax.DotExpr{X: name}), expr(&syntax.DotExpr{X: name, Name: name})},
		{"no module", &syntax.LoadStmt{}, &syntax.LoadStmt{Module: module}},
	} {
		if sametree.Equal([]syntax.Stmt{tc.a}, []syntax.Stmt{tc.b}, sametree.Options{}) || sametree.Equal([]syntax.Stmt{tc.b}, []syntax.Stmt{tc.a}, sametree.Options{}) {
			t.Errorf("%s: equal", tc.what)
		}
	}
}
