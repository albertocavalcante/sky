package checker

import (
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/builtins"
)

// rejectedSyntax reports the constructs of f that the rules reject. Like
// Bazel, it does not look inside a rejected statement. It also returns the
// positions of the load statements in there, which the resolver would report
// again.
func rejectedSyntax(f *syntax.File, rules builtins.SyntaxRules) (diagnostics []Diagnostic, loads map[syntax.Position]bool) {
	if rules == (builtins.SyntaxRules{}) {
		return nil, nil
	}
	loads = make(map[syntax.Position]bool)
	skipLoads := func(stmt syntax.Stmt) {
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if load, ok := n.(*syntax.LoadStmt); ok {
				loads[load.Load] = true
			}
			return true
		})
	}
	report := func(start, end syntax.Position, message string) {
		diagnostics = append(diagnostics, Diagnostic{
			Pos: start, End: end, Severity: SeverityError, Code: "rejected-syntax", Message: message,
		})
	}
	files := rules.Files
	if files == "" {
		files = "this dialect"
	}

	if rules.LoadsFirst {
		seenOther := false
		for _, stmt := range f.Stmts {
			switch stmt := stmt.(type) {
			case *syntax.LoadStmt:
				if seenOther {
					start, end := stmt.Span()
					report(start, end, "load statements must appear before any other statement")
				}
			case *syntax.ExprStmt:
				// Docstrings and other bare strings may precede a load.
				lit, ok := unparen(stmt.X).(*syntax.Literal)
				seenOther = seenOther || !ok || lit.Token != syntax.STRING
			default:
				seenOther = true
			}
		}
	}

	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.IfStmt:
			if rules.NoControl {
				report(n.If, n.If, "if statements are not allowed in "+rules.Files)
				skipLoads(n)
				return false
			}
		case *syntax.ForStmt:
			if rules.NoControl {
				report(n.For, n.For, "for statements are not allowed in "+rules.Files)
				skipLoads(n)
				return false
			}
		case *syntax.DefStmt:
			if rules.NoDef {
				_, end := n.Name.Span()
				report(n.Def, end, "functions may not be defined with def in "+rules.Files)
				skipLoads(n)
				return false
			}
			if rules.NoFunctions {
				_, end := n.Name.Span()
				report(n.Def, end, "functions may not be defined in "+rules.Files)
				skipLoads(n)
				return false
			}
		case *syntax.LambdaExpr:
			if rules.NoFunctions {
				start, end := n.Span()
				report(start, end, "functions may not be defined in "+rules.Files)
				return false
			}
			for _, param := range n.Params {
				star, ok := param.(*syntax.UnaryExpr)
				if rules.NoKeywordOnly && ok && star.X == nil {
					start, end := star.Span()
					report(start, end, "keyword-only parameters after a bare * are not allowed in "+rules.Files)
				}
			}
		case *syntax.LoadStmt:
			if rules.NoLoad {
				start, end := n.Span()
				report(start, end, "load statements may not be used in "+files)
				return false
			}
			if rules.ReservesAssert {
				// Report local bindings named "assert" (both `load(..., assert = "b")`
				// and `load(..., "assert")`), but do not report string source names in
				// `load(..., a = "assert")`.
				for _, to := range n.To {
					if to.Name == "assert" {
						start, end := to.Span()
						report(start, end, `"assert" is a reserved keyword in `+files)
					}
				}
			}
			return false
		case *syntax.Ident:
			if rules.ReservesAssert && n.Name == "assert" {
				start, end := n.Span()
				report(start, end, `"assert" is a reserved keyword in `+files)
			}
		case *syntax.CallExpr:
			if rules.NoStarArgs {
				for _, arg := range n.Args {
					if message := starArgError(arg, rules); message != "" {
						start, end := arg.Span()
						report(start, end, message)
					}
				}
			}
		case *syntax.Literal:
			if rules.NoBytes && n.Token == syntax.BYTES {
				start, end := n.Span()
				report(start, end, "bytes literals are not supported in "+rules.Files)
			}
		}
		return true
	})
	return diagnostics, loads
}

// starArgError says why the rules reject a call argument, or returns "" for
// one they accept.
func starArgError(arg syntax.Expr, rules builtins.SyntaxRules) string {
	unary, ok := arg.(*syntax.UnaryExpr)
	switch {
	case ok && unary.Op == syntax.STAR:
		return "*args arguments are not allowed in " + rules.Files
	case ok && unary.Op == syntax.STARSTAR && !rules.LiteralStarStarArgs:
		return "**kwargs arguments are not allowed in " + rules.Files
	case ok && unary.Op == syntax.STARSTAR:
		if _, literal := unparen(unary.X).(*syntax.DictExpr); !literal {
			return "**kwargs arguments must be a literal dict in " + rules.Files
		}
	}
	return ""
}

// unparen strips parentheses, which Bazel's syntax tree does not record.
func unparen(e syntax.Expr) syntax.Expr {
	for {
		p, ok := e.(*syntax.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}
