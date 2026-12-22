package formatter

import (
	"bytes"
	"fmt"
	"maps"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/escape"
)

// A formatter may make dialect-specific structural changes (such as sorting
// rule attributes or normalizing Bazel labels), so compare the binding of
// unary not to the operators that bind tighter than it independently of those
// rewrites.
type operatorBinding struct {
	operator                        syntax.Token
	enclosingNot, leftNot, rightNot int
}

func verifyNotBindings(src, out []byte, path string) error {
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
	opts := &syntax.FileOptions{}
	parse := func(src []byte) (*annotation.File, error) {
		f, err := annotation.Parse(opts, path, src, 0, annotation.Bazel)
		if err != nil {
			// The values of strings do not matter here.
			f, err = annotation.Parse(opts, path, escape.Mask(src), 0, annotation.Bazel)
		}
		return f, err
	}
	before, err := parse(src)
	if err != nil {
		// An unrelated dialect extension can prevent the runtime parser
		// from checking a risky expression. Refuse an unverified rewrite.
		return fmt.Errorf("%w: %s: cannot verify the operand of not: %w", ErrInvalidFormattedOutput, path, err)
	}
	after, err := parse(out)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	if !maps.Equal(operatorBindings(before.File), operatorBindings(after.File)) {
		return fmt.Errorf("%w: %s: formatting changes the operand of not", ErrInvalidFormattedOutput, path)
	}
	return nil
}

func operatorBindings(file *syntax.File) map[operatorBinding]int {
	bindings := make(map[operatorBinding]int)
	var ancestors []syntax.Node
	syntax.Walk(file, func(node syntax.Node) bool {
		if node == nil {
			ancestors = ancestors[:len(ancestors)-1]
			return true
		}
		if expr, ok := node.(*syntax.BinaryExpr); ok && bindsTighterThanNot(expr.Op) {
			binding := operatorBinding{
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

func bindsTighterThanNot(op syntax.Token) bool {
	return op != syntax.AND && op != syntax.OR
}
