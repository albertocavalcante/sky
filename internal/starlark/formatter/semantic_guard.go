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

// plainSource replaces what does not matter for operators and what the runtime
// parser can reject: the values of strings and numbers, such as "\d" in Buck2 and
// 0644, and the names async and await. It also replaces f-strings and the "/" in
// parameters, which are extensions of Buck2 and not in the Starlark spec. The
// other checks compare their text.
//
// Every token keeps its place, so that an error names the right line.
func plainSource(src []byte) []byte {
	tokens, _ := lexer.Lex(src)
	plain := bytes.Clone(src)
	for i, token := range tokens {
		text := plain[token.Span.Start:token.Span.End]
		switch token.Kind {
		case cstsyntax.KindString, cstsyntax.KindBytes, cstsyntax.KindFString:
			blankString(text)
		case cstsyntax.KindInteger, cstsyntax.KindFloat:
			fill(text, "0")
		case cstsyntax.KindSlash:
			// An operator cannot follow a comma.
			if i > 0 && tokens[i-1].Kind == cstsyntax.KindComma {
				fill(text, "")
				fill(plain[tokens[i-1].Span.Start:tokens[i-1].Span.End], "")
			}
		default:
			if token.Text == "async" || token.Text == "await" {
				fill(text, "name")
			}
		}
	}
	return plain
}

// fill replaces text with the shorter value and spaces.
func fill(text []byte, value string) {
	for i := copy(text, value); i < len(text); i++ {
		text[i] = ' '
	}
}

// blankString replaces a string literal with one that has only spaces and the
// same line breaks. The prefix moves to the end, because a space in front of a
// statement would indent it.
func blankString(literal []byte) {
	prefix := max(0, bytes.IndexAny(literal, `"'`))
	copy(literal, literal[prefix:])
	fill(literal[len(literal)-prefix:], "")
	literal = literal[:len(literal)-prefix]
	quote := 1
	if len(literal) >= 6 && literal[1] == literal[0] && literal[2] == literal[0] {
		quote = 3
	}
	for i := quote; i < len(literal)-quote; i++ {
		escape := literal[i] == '\\' && (literal[i+1] == '\n' || literal[i+1] == '\r')
		switch {
		case escape && bytes.HasPrefix(literal[i+1:], []byte("\r\n")):
			i += 2
		case escape:
			i++
		case quote == 3 && (literal[i] == '\n' || literal[i] == '\r'):
		default:
			literal[i] = ' '
		}
	}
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
