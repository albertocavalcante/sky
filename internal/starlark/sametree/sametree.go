// Package sametree compares Starlark programs by their syntax trees.
//
// Two programs with equal trees do the same. They can differ in layout,
// comments, redundant parentheses, the spelling of literals, and elif for an if
// that is alone in an else.
package sametree

import (
	"fmt"
	"reflect"
	"strings"

	"go.starlark.net/syntax"
)

// Docstrings returns the docstring of the file and those of its functions.
func Docstrings(f *syntax.File) []*syntax.Literal {
	var docs []*syntax.Literal
	add := func(body []syntax.Stmt) {
		if len(body) == 0 {
			return
		}
		if stmt, ok := body[0].(*syntax.ExprStmt); ok {
			if text, ok := stmt.X.(*syntax.Literal); ok && text.Token == syntax.STRING {
				docs = append(docs, text)
			}
		}
	}
	add(f.Stmts)
	syntax.Walk(f, func(n syntax.Node) bool {
		if def, ok := n.(*syntax.DefStmt); ok {
			add(def.Body)
		}
		return true
	})
	return docs
}

// Dump writes the tree v, one node or value on a line. Equal trees have equal
// text. It leaves out positions, comments, parentheses, the spelling of literals
// and what the resolver adds, but not fields that are new in go.starlark.net.
func Dump(v any) string {
	var b strings.Builder
	dump(&b, reflect.ValueOf(v))
	return b.String()
}

var positionType = reflect.TypeFor[syntax.Position]()

func dump(b *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Invalid:
		b.WriteString("nil\n")
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			b.WriteString("nil\n")
			return
		}
		switch n := v.Interface().(type) {
		case *syntax.ParenExpr:
			dump(b, reflect.ValueOf(n.X))
		case fmt.Stringer: // *big.Int
			b.WriteString(n.String() + "\n")
		default:
			dump(b, v.Elem())
		}
	case reflect.Slice:
		_, _ = fmt.Fprintf(b, "%d items\n", v.Len())
		for i := range v.Len() {
			dump(b, v.Index(i))
		}
	case reflect.Struct:
		t := v.Type()
		b.WriteString(t.Name() + "\n")
		for i := range v.NumField() {
			field := t.Field(i)
			if field.Type == positionType || !field.IsExported() {
				continue
			}
			switch field.Name {
			case "Raw", "Binding", "Function":
				continue
			}
			dump(b, v.Field(i))
		}
	default:
		_, _ = fmt.Fprintf(b, "%#v\n", v.Interface())
	}
}
