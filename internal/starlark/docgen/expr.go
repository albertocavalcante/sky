package docgen

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"go.starlark.net/syntax"
)

// maxValueRunes is the longest global value kept before truncation.
const maxValueRunes = 50

// exprToString renders an expression as Starlark source text, reconstructed
// from the syntax tree (so it is normalized: strings are re-quoted, spacing is
// canonical). Only constructs this printer does not know render as "...".
func exprToString(expr syntax.Expr) string {
	var b strings.Builder
	writeExpr(&b, expr)
	return b.String()
}

// FormatExpr renders an expression the way generated documentation does.
func FormatExpr(expr syntax.Expr) string { return exprToString(expr) }

// truncateValue returns the source text of expr, cut to maxValueRunes runes
// (never inside a UTF-8 sequence) and ended with "..." when it was longer.
func truncateValue(expr syntax.Expr) string {
	s := exprToString(expr)
	if utf8.RuneCountInString(s) <= maxValueRunes {
		return s
	}
	return string([]rune(s)[:maxValueRunes-3]) + "..."
}

func writeExpr(b *strings.Builder, expr syntax.Expr) {
	switch e := expr.(type) {
	case nil:
		// Absent operand, such as the missing bound of a slice.
	case *syntax.Ident:
		b.WriteString(e.Name)
	case *syntax.Literal:
		writeLiteral(b, e)
	case *syntax.ParenExpr:
		if _, isTuple := e.X.(*syntax.TupleExpr); isTuple {
			writeExpr(b, e.X) // a tuple writes its own parentheses
			return
		}
		b.WriteByte('(')
		writeExpr(b, e.X)
		b.WriteByte(')')
	case *syntax.UnaryExpr:
		b.WriteString(e.Op.String())
		if e.Op == syntax.NOT {
			b.WriteByte(' ')
		}
		writeExpr(b, e.X)
	case *syntax.BinaryExpr:
		writeExpr(b, e.X)
		b.WriteString(" " + e.Op.String() + " ")
		writeExpr(b, e.Y)
	case *syntax.CondExpr:
		writeExpr(b, e.True)
		b.WriteString(" if ")
		writeExpr(b, e.Cond)
		b.WriteString(" else ")
		writeExpr(b, e.False)
	case *syntax.ListExpr:
		b.WriteByte('[')
		writeExprList(b, e.List)
		b.WriteByte(']')
	case *syntax.TupleExpr:
		b.WriteByte('(')
		writeExprList(b, e.List)
		if len(e.List) == 1 {
			b.WriteByte(',')
		}
		b.WriteByte(')')
	case *syntax.DictExpr:
		b.WriteByte('{')
		writeExprList(b, e.List)
		b.WriteByte('}')
	case *syntax.DictEntry:
		writeExpr(b, e.Key)
		b.WriteString(": ")
		writeExpr(b, e.Value)
	case *syntax.CallExpr:
		writeExpr(b, e.Fn)
		b.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			// Keyword arguments are written name=value, as in the signature.
			if kw, ok := arg.(*syntax.BinaryExpr); ok && kw.Op == syntax.EQ {
				writeExpr(b, kw.X)
				b.WriteByte('=')
				writeExpr(b, kw.Y)
				continue
			}
			writeExpr(b, arg)
		}
		b.WriteByte(')')
	case *syntax.DotExpr:
		writeExpr(b, e.X)
		b.WriteString("." + e.Name.Name)
	case *syntax.IndexExpr:
		writeExpr(b, e.X)
		b.WriteByte('[')
		writeExpr(b, e.Y)
		b.WriteByte(']')
	case *syntax.SliceExpr:
		writeExpr(b, e.X)
		b.WriteByte('[')
		writeExpr(b, e.Lo)
		b.WriteByte(':')
		writeExpr(b, e.Hi)
		if e.Step != nil {
			b.WriteByte(':')
			writeExpr(b, e.Step)
		}
		b.WriteByte(']')
	case *syntax.LambdaExpr:
		b.WriteString("lambda")
		for i, p := range e.Params {
			if i == 0 {
				b.WriteByte(' ')
			} else {
				b.WriteString(", ")
			}
			writeParam(b, p)
		}
		b.WriteString(": ")
		writeExpr(b, e.Body)
	case *syntax.Comprehension:
		open, closer := byte('['), byte(']')
		if e.Curly {
			open, closer = '{', '}'
		}
		b.WriteByte(open)
		writeExpr(b, e.Body)
		for _, clause := range e.Clauses {
			switch c := clause.(type) {
			case *syntax.ForClause:
				b.WriteString(" for ")
				writeExpr(b, c.Vars)
				b.WriteString(" in ")
				writeExpr(b, c.X)
			case *syntax.IfClause:
				b.WriteString(" if ")
				writeExpr(b, c.Cond)
			}
		}
		b.WriteByte(closer)
	default:
		b.WriteString("...")
	}
}

func writeExprList(b *strings.Builder, list []syntax.Expr) {
	for i, x := range list {
		if i > 0 {
			b.WriteString(", ")
		}
		writeExpr(b, x)
	}
}

// writeParam writes a lambda parameter (name, name=default, *args, **kwargs).
func writeParam(b *strings.Builder, p syntax.Expr) {
	if kw, ok := p.(*syntax.BinaryExpr); ok && kw.Op == syntax.EQ {
		writeExpr(b, kw.X)
		b.WriteByte('=')
		writeExpr(b, kw.Y)
		return
	}
	writeExpr(b, p)
}

func writeLiteral(b *strings.Builder, lit *syntax.Literal) {
	switch v := lit.Value.(type) {
	case string:
		if lit.Token == syntax.BYTES {
			b.WriteByte('b')
		}
		b.WriteString(strconv.Quote(v))
	default:
		// Numbers keep their source spelling (0x10, 1e3, ...).
		b.WriteString(lit.Raw)
	}
}

// CleanDocstring normalizes a docstring the way PEP 257 describes (and
// inspect.cleandoc implements), removing shared indentation and outer blank
// lines before structured parsing or Markdown rendering.
func CleanDocstring(s string) string {
	return dedentDocstring(s)
}

var normalizeNewlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// dedentDocstring normalizes a docstring the way PEP 257 describes (and
// inspect.cleandoc implements), which Starlark docstring conventions share:
// leading tabs expand to 8 columns, the first line is stripped, the common
// indentation of the remaining non-blank lines is removed, blank lines are
// emptied, and leading and trailing blank lines are dropped.
func dedentDocstring(s string) string {
	s = normalizeNewlines.Replace(s)
	lines := strings.Split(s, "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = expandLeadingTabs(lines[i])
	}

	margin := -1
	for _, line := range lines[1:] {
		trimmed := strings.TrimLeft(line, " ")
		if strings.TrimSpace(trimmed) == "" {
			continue
		}
		if indent := len(line) - len(trimmed); margin < 0 || indent < margin {
			margin = indent
		}
	}

	lines[0] = strings.TrimLeft(lines[0], " \t")
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			lines[i] = ""
		} else if margin > 0 {
			lines[i] = lines[i][margin:]
		}
	}
	if strings.TrimSpace(lines[0]) == "" {
		lines[0] = ""
	}

	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	return strings.TrimRight(strings.Join(lines, "\n"), " \t")
}

// expandLeadingTabs replaces tabs in a line's leading whitespace by spaces up
// to the next multiple of 8 columns.
func expandLeadingTabs(line string) string {
	var b strings.Builder
	col := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			b.WriteByte(' ')
			col++
		case '\t':
			n := 8 - col%8
			b.WriteString(strings.Repeat(" ", n))
			col += n
		default:
			return b.String() + line[i:]
		}
	}
	return b.String()
}
