package annotation

import (
	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cst "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"
)

const notAllowed = " is not allowed in a type annotation"

// isEllipsis reports whether three tokens are the three dots of one "...".
func isEllipsis(tokens []lexer.Token) bool {
	for i, tok := range tokens {
		if tok.Kind != cst.KindDot || i > 0 && tokens[i-1].Span.End != tok.Span.Start {
			return false
		}
	}
	return true
}

// literal returns the offset of the first literal in a type and what it is. The
// tokens still tell a number from "...", which the tree does not.
func literal(a annotation) (offset int, what string) {
	for _, tok := range a.tokens {
		switch tok.Kind {
		case cst.KindString, cst.KindBytes:
			return tok.Span.Start, "a string"
		case cst.KindInteger, cst.KindFloat:
			return tok.Span.Start, "a number"
		}
	}
	return 0, ""
}

// checkType reports the first part of a type that Buck2 does not take for one,
// other than a literal.
func checkType(typ syntax.Expr) (syntax.Error, bool) {
	c := typeChecker{}
	c.typ(typ)
	return c.err, c.bad
}

type typeChecker struct {
	err syntax.Error
	bad bool
}

func (c *typeChecker) report(e syntax.Expr, msg string) {
	if !c.bad {
		c.bad = true
		c.err = syntax.Error{Pos: syntax.Start(e), Msg: msg}
	}
}

func (c *typeChecker) typ(e syntax.Expr) {
	switch e := e.(type) {
	case *syntax.Ident, *syntax.Literal:
	case *syntax.ParenExpr:
		c.typ(e.X)
	case *syntax.TupleExpr:
		for _, x := range e.List {
			c.typ(x)
		}
	case *syntax.DotExpr:
		c.path(e)
	case *syntax.IndexExpr:
		c.path(e.X)
		args, ok := e.Y.(*syntax.TupleExpr)
		switch {
		case !ok:
			c.typ(e.Y)
		case len(args.List) != 2:
			c.report(e, "a type takes one or two arguments in brackets")
		default:
			c.argument(args.List[0])
			c.argument(args.List[1])
		}
	case *syntax.BinaryExpr:
		if e.Op != syntax.PIPE {
			c.report(e, "the operator "+e.Op.String()+notAllowed)
			return
		}
		c.typ(e.X)
		c.typ(e.Y)
	case *syntax.ListExpr:
		// An old way to write a union.
		if len(e.List) < 2 {
			c.report(e, "a list of less than two types"+notAllowed)
			return
		}
		for _, x := range e.List {
			c.typ(x)
		}
	case *syntax.CallExpr:
		c.report(e, "a call"+notAllowed)
	default:
		c.report(e, "this expression"+notAllowed)
	}
}

// argument checks one of two arguments in brackets. Only there, a list may have any
// length, as in typing.Callable[[int], str].
func (c *typeChecker) argument(e syntax.Expr) {
	list, ok := unparen(e).(*syntax.ListExpr)
	if !ok {
		c.typ(e)
		return
	}
	for _, x := range list.List {
		c.argument(x)
	}
}

// path checks a name or a path such as a.b.
func (c *typeChecker) path(e syntax.Expr) {
	last := ""
	for x := unparen(e); ; {
		switch y := x.(type) {
		case *syntax.Ident:
			if last == "type" {
				c.report(e, ".type"+notAllowed+": write the name in front of it only")
			}
			return
		case *syntax.DotExpr:
			if last == "" {
				last = y.Name.Name
			}
			x = unparen(y.X)
		default:
			c.report(e, "want a name such as a or a.b in a type annotation")
			return
		}
	}
}

func unparen(e syntax.Expr) syntax.Expr {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}
