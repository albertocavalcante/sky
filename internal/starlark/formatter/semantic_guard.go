package formatter

import (
	"bytes"
	"fmt"
	"maps"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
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
	before, err := annotation.Parse(opts, path, plainSource(src), 0, annotation.Bazel)
	if err != nil {
		// An unrelated dialect extension can prevent the runtime parser
		// from checking a risky expression. Refuse an unverified rewrite.
		return fmt.Errorf("%w: %s: cannot verify the operand of not: %w", ErrInvalidFormattedOutput, path, err)
	}
	after, err := annotation.Parse(opts, path, plainSource(out), 0, annotation.Bazel)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	if !maps.Equal(operatorBindings(before.File), operatorBindings(after.File)) {
		return fmt.Errorf("%w: %s: formatting changes the operand of not", ErrInvalidFormattedOutput, path)
	}
	return nil
}

// plainSource replaces what does not matter for operators and what buildtools
// reads but the runtime parser can reject: the values of strings and numbers,
// such as "\d" in Buck2 and 0644, and the names async and await.
func plainSource(src []byte) []byte {
	tokens, _ := lexer.Lex(src)
	var plain []byte
	end := 0
	for _, token := range tokens {
		text := ""
		switch token.Kind {
		case cstsyntax.KindString, cstsyntax.KindBytes:
			text = `"s"`
		case cstsyntax.KindInteger, cstsyntax.KindFloat:
			text = "0"
		default:
			if token.Text != "async" && token.Text != "await" {
				continue
			}
			text = "name"
		}
		plain = append(plain, src[end:token.Span.Start]...)
		plain = append(plain, text...)
		end = token.Span.End
	}
	return append(plain, src[end:]...)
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
