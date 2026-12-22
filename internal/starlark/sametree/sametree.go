// Package sametree compares Starlark programs by their syntax trees.
//
// Two programs with equal trees do the same. They can differ in layout,
// comments, redundant parentheses, the spelling of literals, and elif for an if
// that is alone in an else. With [Options].IgnoreStringStatementSpace, strings
// that are statements can also differ in whitespace.
package sametree

import (
	"fmt"
	"reflect"
	"strings"

	"go.starlark.net/syntax"
)

// Options says what else may differ.
type Options struct {
	// IgnoreStringStatementSpace leaves the whitespace out of each string that is
	// a statement by itself, such as a docstring. Such a string has no effect on
	// the program, and a formatter that indents it again changes its value. All
	// whitespace is left out, because an escaped line end joins the indentation of
	// a line to the line before. A host that shows docstrings can show the
	// difference.
	IgnoreStringStatementSpace bool
}

// Dump writes the tree v, one node or value on a line. Equal trees have equal
// text. It leaves out positions, comments, parentheses, the spelling of literals
// and what the resolver adds, but not fields that are new in go.starlark.net.
func Dump(v any, opts Options) string {
	var b strings.Builder
	opts.dump(&b, reflect.ValueOf(v))
	return b.String()
}

var positionType = reflect.TypeFor[syntax.Position]()

func (opts Options) dump(b *strings.Builder, v reflect.Value) {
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
			opts.dump(b, reflect.ValueOf(n.X))
		case *syntax.ExprStmt:
			if opts.IgnoreStringStatementSpace {
				if text, ok := stringOf(n.X); ok {
					_, _ = fmt.Fprintf(b, "string statement %q\n", strings.Join(strings.Fields(text), ""))
					return
				}
			}
			opts.dump(b, v.Elem())
		case fmt.Stringer: // *big.Int
			b.WriteString(n.String() + "\n")
		default:
			opts.dump(b, v.Elem())
		}
	case reflect.Slice:
		_, _ = fmt.Fprintf(b, "%d items\n", v.Len())
		for i := range v.Len() {
			opts.dump(b, v.Index(i))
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
			opts.dump(b, v.Field(i))
		}
	default:
		_, _ = fmt.Fprintf(b, "%#v\n", v.Interface())
	}
}

func stringOf(e syntax.Expr) (string, bool) {
	for {
		paren, ok := e.(*syntax.ParenExpr)
		if !ok {
			break
		}
		e = paren.X
	}
	if literal, ok := e.(*syntax.Literal); ok && literal.Token == syntax.STRING {
		return literal.Value.(string), true
	}
	return "", false
}
