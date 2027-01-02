// Package lexical finds the comments and strings of Starlark source.
package lexical

import (
	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
)

// Scan returns where the comments and the string literals of src are, in order. A
// comment goes from its "#" to the line break, without it. A string includes
// its prefix, such as r. An unclosed string on one line ends at the line break.
//
// src can be incomplete or wrong, but it must not start inside of a string.
func Scan(src []byte) (comments, literals []syntax.Span) {
	tokens, _ := lexer.Lex(src)
	for _, token := range tokens {
		start := token.Span.Start
		for _, piece := range token.Leading {
			start -= len(piece.Text())
		}
		for _, piece := range token.Leading {
			end := start + len(piece.Text())
			if piece.Kind() == syntax.TriviaComment {
				comments = append(comments, syntax.Span{Start: start, End: end})
			}
			start = end
		}
		switch token.Kind {
		case syntax.KindString, syntax.KindBytes, syntax.KindFString:
			literals = append(literals, token.Span)
		}
	}
	return comments, literals
}
