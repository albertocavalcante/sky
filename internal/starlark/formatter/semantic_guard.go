package formatter

import (
	"bytes"
	"fmt"
	"maps"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"
)

// A formatter may make dialect-specific structural changes (such as sorting
// rule attributes or normalizing Bazel labels), so compare the binding of
// unary not to comparison operators independently of those rewrites.
type comparisonBinding struct {
	operator                        syntax.Token
	enclosingNot, leftNot, rightNot int
}

func verifyComparisonBindings(src, out []byte, path string) error {
	if !bytes.Contains(src, []byte("not")) || bytes.Equal(src, out) {
		return nil
	}
	tokens, _ := lexer.Lex(src)
	hasNot := false
	for _, token := range tokens {
		if token.Kind == cstsyntax.KindNot {
			hasNot = true
			break
		}
	}
	if !hasNot {
		return nil
	}
	opts := syntax.FileOptions{Types: syntax.TypesParseOnly}
	before, err := opts.Parse(path, src, 0)
	if err != nil {
		// An unrelated dialect extension can prevent the runtime parser
		// from checking a risky expression. Refuse an unverified rewrite.
		return fmt.Errorf("%w: %s: cannot verify not/comparison binding: %w", ErrInvalidFormattedOutput, path, err)
	}
	after, err := opts.Parse(path, out, 0)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	if !maps.Equal(comparisonBindings(before), comparisonBindings(after)) {
		return fmt.Errorf("%w: %s: formatting changes not/comparison binding", ErrInvalidFormattedOutput, path)
	}
	return nil
}

func comparisonBindings(file *syntax.File) map[comparisonBinding]int {
	bindings := make(map[comparisonBinding]int)
	var ancestors []syntax.Node
	syntax.Walk(file, func(node syntax.Node) bool {
		if node == nil {
			ancestors = ancestors[:len(ancestors)-1]
			return true
		}
		if expr, ok := node.(*syntax.BinaryExpr); ok && isComparison(expr.Op) {
			binding := comparisonBinding{
				operator: expr.Op,
				leftNot:  leadingNot(expr.X),
				rightNot: leadingNot(expr.Y),
			}
			for i := len(ancestors) - 1; i >= 0; i-- {
				switch parent := ancestors[i].(type) {
				case *syntax.ParenExpr:
					continue
				case *syntax.UnaryExpr:
					if parent.Op == syntax.NOT {
						binding.enclosingNot++
						continue
					}
				}
				break
			}
			if binding.enclosingNot+binding.leftNot+binding.rightNot != 0 {
				bindings[binding]++
			}
		}
		ancestors = append(ancestors, node)
		return true
	})
	return bindings
}

func leadingNot(expr syntax.Expr) int {
	count := 0
	for {
		switch n := expr.(type) {
		case *syntax.ParenExpr:
			expr = n.X
		case *syntax.UnaryExpr:
			if n.Op != syntax.NOT {
				return count
			}
			count++
			expr = n.X
		default:
			return count
		}
	}
}

func isComparison(op syntax.Token) bool {
	switch op {
	case syntax.IN, syntax.NOT_IN, syntax.EQL, syntax.NEQ, syntax.LT, syntax.LE, syntax.GT, syntax.GE:
		return true
	default:
		return false
	}
}
