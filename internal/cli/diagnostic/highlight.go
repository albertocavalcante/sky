package diagnostic

import (
	"fmt"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
)

// Source offsets are bytes. Display columns and diagnostic coordinates are
// computed separately, before any terminal sequences are added.
type sourceLine struct {
	text   string
	styles []style
}

type style byte

const (
	comment    style = 3 // italic, keeping the terminal foreground
	strLiteral style = 32
	constant   style = 34
	keyword    style = 35
	function   style = 36
)

// Bound the extra token stream on generated files. Never start lexing in the
// middle of a file, where a triple-quoted string can look like ordinary code.
const maxHighlightBytes = 256 << 10

func syntaxStyles(src []byte) []style {
	if len(src) > maxHighlightBytes {
		return nil
	}
	styles := make([]style, len(src))
	tokens, _ := lexer.Lex(src)
	var prev syntax.Kind
	for _, tok := range tokens {
		start, end := tok.Span.Start, tok.Span.End
		// Comments belong to the following token, including EOF.
		pos := start
		for i := len(tok.Leading) - 1; i >= 0; i-- {
			part := tok.Leading[i]
			left := pos - len(part.Text())
			if part.Kind() == syntax.TriviaComment {
				for j := left; j < pos; j++ {
					styles[j] = comment
				}
			}
			pos = left
		}

		var color style
		switch tok.Kind {
		case syntax.KindString, syntax.KindBytes:
			color = strLiteral
		case syntax.KindInteger, syntax.KindFloat:
			color = constant
		case syntax.KindAnd, syntax.KindBreak, syntax.KindContinue, syntax.KindDef,
			syntax.KindElif, syntax.KindElse, syntax.KindFor, syntax.KindIf, syntax.KindIn,
			syntax.KindLambda, syntax.KindLoad, syntax.KindNot, syntax.KindOr,
			syntax.KindPass, syntax.KindReturn, syntax.KindWhile:
			color = keyword
		case syntax.KindIdentifier:
			switch {
			case prev == syntax.KindDef:
				color = function
			case tok.Text == "True" || tok.Text == "False" || tok.Text == "None":
				color = constant
			}
		}
		prev = tok.Kind
		for i := start; i < end; i++ {
			styles[i] = color
		}
	}
	return styles
}

// Change style only at visible grapheme boundaries. Reset before an ellipsis
// or the end of the line so a clipped token cannot color the next row.
type sourceWriter struct {
	strings.Builder
	active style
}

func (b *sourceWriter) set(next style) {
	if next == b.active {
		return
	}
	if b.active != 0 {
		b.WriteString("\x1b[0m")
	}
	if next != 0 {
		fmt.Fprintf(&b.Builder, "\x1b[%dm", next)
	}
	b.active = next
}

func (b *sourceWriter) cluster(line sourceLine, offset int, text string) {
	if line.styles != nil {
		b.set(line.styles[offset])
	}
	b.WriteString(text)
}
