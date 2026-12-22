package gocompat

import (
	"fmt"
	"go/ast"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/syntax"
)

// tree is what a program says, in three parts that are compared one by one, so
// that a change in one does not hide a change in another.
type tree struct {
	rest    []string // the syntax tree, one node or value a line
	loads   []string // each load statement with the number of statements before it
	names   []string // each loaded name with its module, sorted
	strings []string // docstrings
}

// changes says how after differs from before. Only this may differ: positions,
// blank lines and comments, parentheses that change nothing, and how a number or
// a string is spelled. With sorted, the order of dict entries may differ too.
func changes(before, after string, sorted bool) []string {
	if before == after {
		return nil
	}
	old, err := parseTree(before, sorted)
	if err != nil {
		return []string{fmt.Sprintf("cannot read the program: %v", err)}
	}
	now, err := parseTree(after, sorted)
	if err != nil {
		return []string{fmt.Sprintf("the result does not parse: %v", err)}
	}
	var list []string
	if d := difference(old.rest, now.rest); d != "" {
		list = append(list, "the syntax tree changes: "+d)
	}
	if d := difference(old.names, now.names); d != "" {
		list = append(list, "the loaded names change: "+d)
	} else if d := difference(old.loads, now.loads); d != "" {
		list = append(list, "loads are moved, merged or sorted: "+d)
	}
	if d := difference(trimLines(old.strings), trimLines(now.strings)); d != "" {
		list = append(list, "the text of a docstring changes: "+d)
	} else if d := difference(old.strings, now.strings); d != "" {
		list = append(list, "the indentation in a docstring changes: "+d)
	}
	return list
}

func difference(old, now []string) string {
	for i := range max(len(old), len(now)) {
		a, b := "nothing", "nothing"
		if i < len(old) {
			a = old[i]
		}
		if i < len(now) {
			b = now[i]
		}
		if a != b {
			return fmt.Sprintf("%.100q, was %.100q", b, a)
		}
	}
	return ""
}

func trimLines(docs []string) []string {
	var trimmed []string
	for _, doc := range docs {
		var lines []string
		for line := range strings.SplitSeq(doc, "\n") {
			lines = append(lines, strings.TrimSpace(line))
		}
		trimmed = append(trimmed, strings.Join(lines, "\n"))
	}
	return trimmed
}

func parseTree(src string, sorted bool) (*tree, error) {
	f, err := allOptions.Parse("x.star", src, 0)
	if err != nil {
		return nil, err
	}
	t := &tree{}
	takeDoc := func(body []syntax.Stmt) {
		if len(body) == 0 {
			return
		}
		if stmt, ok := body[0].(*syntax.ExprStmt); ok {
			if text, ok := stmt.X.(*syntax.Literal); ok && text.Token == syntax.STRING {
				t.strings = append(t.strings, text.Value.(string))
				text.Value = "docstring"
			}
		}
	}
	takeDoc(f.Stmts)
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.DefStmt:
			takeDoc(n.Body)
		case *syntax.DictExpr:
			if sorted {
				slices.SortFunc(n.List, func(a, b syntax.Expr) int { return strings.Compare(dump(a), dump(b)) })
			}
		}
		return true
	})
	var stmts []syntax.Stmt
	for _, stmt := range f.Stmts {
		load, ok := stmt.(*syntax.LoadStmt)
		if !ok {
			stmts = append(stmts, stmt)
			continue
		}
		text := fmt.Sprintf("after %d: %q", len(stmts), load.ModuleName())
		for i, from := range load.From {
			name := fmt.Sprintf("%s=%s", load.To[i].Name, from.Name)
			text += " " + name
			t.names = append(t.names, fmt.Sprintf("%q %s", load.ModuleName(), name))
		}
		t.loads = append(t.loads, text)
	}
	slices.Sort(t.names)
	t.names = slices.Compact(t.names)
	t.rest = strings.Split(dump(stmts), "\n")
	return t, nil
}

func dump(v any) string {
	var b strings.Builder
	dumpValue(&b, reflect.ValueOf(v))
	return b.String()
}

var positionType = reflect.TypeFor[syntax.Position]()

// dumpValue writes every field of a node except positions, the spelling of a
// literal and what the resolver adds. A field that is new in starlark-go is
// written too.
func dumpValue(b *strings.Builder, v reflect.Value) {
	if !v.IsValid() {
		b.WriteString("nil\n")
		return
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			b.WriteString("nil\n")
			return
		}
		switch n := v.Interface().(type) {
		case *syntax.ParenExpr:
			dumpValue(b, reflect.ValueOf(n.X))
		case fmt.Stringer: // *big.Int
			b.WriteString(n.String() + "\n")
		default:
			dumpValue(b, v.Elem())
		}
	case reflect.Slice:
		fmt.Fprintf(b, "%d items\n", v.Len())
		for i := range v.Len() {
			dumpValue(b, v.Index(i))
		}
	case reflect.Struct:
		b.WriteString(v.Type().Name() + "\n")
		for i := range v.NumField() {
			field := v.Type().Field(i)
			if field.Type == positionType || !ast.IsExported(field.Name) ||
				slices.Contains([]string{"Raw", "Binding", "Function"}, field.Name) {
				continue
			}
			dumpValue(b, v.Field(i))
		}
	default:
		fmt.Fprintf(b, "%#v\n", v.Interface())
	}
}

func TestChanges(t *testing.T) {
	for _, test := range []struct{ before, after, want string }{
		{"d[1, 2]", "d[2, 1]", "the syntax tree changes"},
		{"def f():\n    return 1 - 2\n", "def f():\n    return 1 + 2\n", "the syntax tree changes"},
		{"x = 1", "x = 1.0", "the syntax tree changes"},
		{"x = 'a'", "x = b'a'", "the syntax tree changes"},
		{"x = (1,)", "x = 1", "the syntax tree changes"},
		{"f(a = 1)", "f(b = 1)", "the syntax tree changes"},
		{"x = {1: 0, 2: 0}", "x = {2: 0, 1: 0}", "the syntax tree changes"},
		{"x = 1", "x = 1\npass", "the syntax tree changes"},
		{"x = 1", "", "the syntax tree changes"},
		{"x = 1", "x = ", "the result does not parse"},
		{"load('a', 'b')", "load('a', 'c')", "the loaded names change"},
		{"load('a', 'b')\nx = 1", "x = 1\nload('a', 'b')", "loads are moved"},
		{"load('a', 'b')\nload('a', 'c')", "load('a', 'b', 'c')", "loads are moved"},
		{"def f():\n  'a\\n  b'", "def f():\n  'a\\n b'", "the indentation in a docstring"},
		{"def f():\n  'a'", "def f():\n  'b'", "the text of a docstring"},
		{"x = ((1) + 0x10)  # c", "\n\nx = 1 + 16", ""},
		{"x = 'a'", "x = \"\\x61\"", ""},
	} {
		got := strings.Join(changes(test.before, test.after, false), "\n")
		if !strings.HasPrefix(got, test.want) || (test.want == "") != (got == "") || strings.Contains(got, "\n") {
			t.Errorf("%q to %q: %q, want one that starts with %q", test.before, test.after, got, test.want)
		}
	}
	if got := changes("x = {1: 0, 2: f(1, 2)}", "x = {2: f(1, 2), 1: 0}", true); got != nil {
		t.Errorf("sorted dict: %q", got)
	}
	if got := changes("x = {1: 0, 2: 3}", "x = {2: 0, 1: 3}", true); got == nil {
		t.Error("values that change places in a dict are not reported")
	}
}
