// Package lexical finds the tokens, comments and strings of Starlark source, which
// can be incomplete.
package lexical

import (
	"bytes"
	"iter"
	"slices"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
)

// Scan returns where the comments and the string literals of src are, in order.
// A comment goes from its "#" to the line break, without it. A string includes
// its prefix, such as r. An unclosed string on one line ends at the line break.
//
// src can be incomplete or wrong, but it must not start inside of a string.
func Scan(src []byte) (comments, literals []syntax.Span) {
	for _, token := range Tokens(src) {
		comments = slices.AppendSeq(comments, Comments(token))
		switch token.Kind {
		case syntax.KindString, syntax.KindBytes, syntax.KindFString:
			literals = append(literals, token.Span)
		}
	}
	return comments, literals
}

// Tokens returns the tokens of src. Use their spans for the text: in Text, a
// carriage return that is not part of a CRLF is a space.
func Tokens(src []byte) []lexer.Token {
	tokens, _ := lexer.Lex(withoutLoneReturns(src))
	return tokens
}

// withoutLoneReturns returns src with a space for each carriage return that is
// not part of a CRLF. For the lexer it is a line break, which ends a string or a
// comment. For buildtools, which parses the same files, it is not.
func withoutLoneReturns(src []byte) []byte {
	out := src
	for i, c := range src {
		if c != '\r' || i+1 < len(src) && src[i+1] == '\n' {
			continue
		}
		if &out[0] == &src[0] {
			out = bytes.Clone(src)
		}
		out[i] = ' '
	}
	return out
}

// Comments yields where the comments between token and the one before it are.
func Comments(token lexer.Token) iter.Seq[syntax.Span] {
	return func(yield func(syntax.Span) bool) {
		start := token.Span.Start
		for _, piece := range token.Leading {
			start -= len(piece.Text())
		}
		for _, piece := range token.Leading {
			end := start + len(piece.Text())
			if piece.Kind() == syntax.TriviaComment && !yield(syntax.Span{Start: start, End: end}) {
				return
			}
			start = end
		}
	}
}
