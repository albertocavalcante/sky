package sametree_test

import (
	"reflect"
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
		before, after := sametree.Dump(parse(t, tc.before).Stmts, sametree.Options{}), sametree.Dump(parse(t, tc.after).Stmts, sametree.Options{})
		if (before == after) != tc.same {
			t.Errorf("%q and %q: want same %v\n%s\n%s", tc.before, tc.after, tc.same, before, after)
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
		if got := sametree.Dump(before, loose) == sametree.Dump(after, loose); got != tc.same {
			t.Errorf("%q and %q: same is %v", tc.before, tc.after, got)
		}
		if sametree.Dump(before, sametree.Options{}) == sametree.Dump(after, sametree.Options{}) {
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
	if sametree.Dump(list, sametree.Options{}) == sametree.Dump(dict, sametree.Options{}) {
		t.Error("Comprehension.Curly makes no difference")
	}
	// The others say nothing about the program.
	exceptions := map[string]bool{"Literal.Raw": true, "Ident.Binding": true, "DefStmt.Function": true, "LambdaExpr.Function": true, "Comprehension.Curly": true}
	opts := syntax.FileOptions{Set: true, While: true, TopLevelControl: true, Types: syntax.TypesParseOnly}
	fields := map[string]bool{}
	for name, pair := range fieldPairs {
		typeName, fieldName, _ := strings.Cut(name, ".")
		var trees, others [2]string // others are without the field
		for i, src := range pair {
			f, err := opts.Parse("x.star", src, 0)
			if err != nil {
				t.Fatal(err)
			}
			trees[i] = sametree.Dump(f.Stmts, sametree.Options{})
			var nodes []reflect.Value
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
					nodes = append(nodes, node)
				}
				return true
			})
			for _, node := range nodes {
				node.FieldByName(fieldName).SetZero()
			}
			others[i] = sametree.Dump(f.Stmts, sametree.Options{})
		}
		if trees[0] == trees[1] {
			t.Errorf("%s: %q and %q have the same tree", name, pair[0], pair[1])
		}
		if others[0] != others[1] {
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
