// Package annotation reads type annotations in Starlark source. The parser of
// go.starlark.net knows only a part of their syntax, and its resolver knows none.
//
// An annotation stands behind a parameter ("x: int"), a parameter list
// ("-> int") or the target of an assignment ("x: int = 1"). The rules for its
// type are those of starlark-rust, the interpreter of Buck2: see parser_rd.rs and
// type_expr.rs in starlark-rust/starlark_syntax/src/syntax of facebook/buck2 at
// 588f3e828a606321a670492562b4f4c7697f2201.
package annotation

import (
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cst "github.com/albertocavalcante/starlark-cst-go/syntax"
)

// site says where an annotation stands.
type site int

const (
	parameter site = iota
	result
	assignment
)

// annotation is one annotation. Its fields are byte offsets in the source.
type annotation struct {
	site       site
	mark       int           // the ":" or "->"
	start, end int           // the type
	owner      int           // the statement that has the annotation
	tokens     []lexer.Token // the tokens of the type
}

// find returns the annotations of src in source order. It looks at tokens only, so
// src need not be valid. An annotation without a type is not one.
func find(src []byte) []annotation {
	tokens, _ := lexer.Lex(src)
	f := finder{tokens: tokens}
	for f.kind(0) != cst.KindEOF {
		f.statement()
	}
	return f.found
}

type finder struct {
	tokens []lexer.Token // ends with KindEOF
	next   int
	found  []annotation
}

func (f *finder) kind(ahead int) cst.Kind {
	return f.tokens[min(f.next+ahead, len(f.tokens)-1)].Kind
}

// statement reads one simple statement or the header of a compound one.
func (f *finder) statement() {
	owner := f.tokens[f.next].Span.Start
	switch f.kind(0) {
	case cst.KindNewline, cst.KindIndent, cst.KindDedent, cst.KindSemi, cst.KindColon:
		f.next++
	case cst.KindDef:
		f.function(owner)
	case cst.KindIf, cst.KindElif, cst.KindElse, cst.KindFor, cst.KindWhile:
		f.skip(cst.KindColon)
		if f.kind(0) == cst.KindColon {
			f.next++
		}
	default:
		if f.skip(cst.KindColon, cst.KindAssign) == cst.KindColon {
			f.annotation(assignment, owner, 1, cst.KindAssign, cst.KindColon)
		}
		for !endsStatement(f.kind(0)) {
			f.next++
		}
	}
}

// function reads the header of a def statement up to its last colon.
func (f *finder) function(owner int) {
	f.next++
	if f.kind(0) != cst.KindIdentifier || f.kind(1) != cst.KindLParen {
		return
	}
	f.next += 2
	for f.kind(0) != cst.KindRParen {
		if k := f.kind(0); k == cst.KindStar || k == cst.KindStarStar {
			f.next++
		}
		if f.kind(0) == cst.KindIdentifier && f.kind(1) == cst.KindColon {
			f.next++
			f.annotation(parameter, owner, 1, cst.KindAssign, cst.KindComma)
		}
		if f.skip(cst.KindComma) != cst.KindComma {
			break
		}
		f.next++
	}
	if f.kind(0) != cst.KindRParen {
		return
	}
	f.next++
	if f.kind(0) == cst.KindMinus && f.kind(1) == cst.KindGt && f.tokens[f.next].Span.End == f.tokens[f.next+1].Span.Start {
		f.annotation(result, owner, 2, cst.KindColon)
	}
	if f.kind(0) == cst.KindColon {
		f.next++
	}
}

// annotation reads a mark of the given number of tokens and the type behind it,
// which goes up to one of the stop kinds.
func (f *finder) annotation(at site, owner, mark int, stop ...cst.Kind) {
	a := annotation{site: at, mark: f.tokens[f.next].Span.Start, owner: owner}
	f.next += mark
	first := f.next
	f.skip(stop...)
	if f.next == first {
		return
	}
	a.tokens = f.tokens[first:f.next]
	a.start, a.end = a.tokens[0].Span.Start, a.tokens[len(a.tokens)-1].Span.End
	f.found = append(f.found, a)
}

// skip moves to the next token of one of the stop kinds that is in no bracket and
// does not belong to a lambda, and returns its kind. It stops before that at the
// end of the statement, at an assignment operator such as "+=", and at a closing
// bracket that was not opened.
func (f *finder) skip(stop ...cst.Kind) cst.Kind {
	depth, lambdas := 0, 0
	for ; ; f.next++ {
		k := f.kind(0)
		if k == cst.KindEOF {
			return k
		}
		switch k {
		case cst.KindLParen, cst.KindLBracket, cst.KindLBrace:
			depth++
			continue
		case cst.KindRParen, cst.KindRBracket, cst.KindRBrace:
			if depth == 0 {
				return k
			}
			depth--
			continue
		}
		if depth > 0 {
			continue
		}
		if endsStatement(k) || augments(k) {
			return k
		}
		if lambdas > 0 {
			// Up to its colon, "," and "=" belong to the parameters of a lambda.
			switch k {
			case cst.KindLambda:
				lambdas++
			case cst.KindColon:
				lambdas--
			}
			continue
		}
		if k == cst.KindLambda {
			lambdas++
			continue
		}
		for _, s := range stop {
			if k == s {
				return k
			}
		}
	}
}

func endsStatement(k cst.Kind) bool {
	switch k {
	case cst.KindNewline, cst.KindIndent, cst.KindDedent, cst.KindSemi, cst.KindEOF:
		return true
	}
	return false
}

func augments(k cst.Kind) bool {
	switch k {
	case cst.KindPlusAssign, cst.KindMinusAssign, cst.KindStarAssign, cst.KindSlashAssign,
		cst.KindSlashSlashAssign, cst.KindPercentAssign, cst.KindAmpAssign, cst.KindPipeAssign,
		cst.KindCaretAssign, cst.KindLtLtAssign, cst.KindGtGtAssign, cst.KindStarStarAssign:
		return true
	}
	return false
}

// Erase returns src with its annotations replaced by spaces. Every remaining
// character keeps its line and column, but not always its byte offset: a line break
// outside of parentheses gets a backslash.
func Erase(src []byte) []byte { return erase(src, find(src)) }

func erase(src []byte, annotations []annotation) []byte {
	if len(annotations) == 0 {
		return src
	}
	out := make([]byte, 0, len(src)+8)
	copied := 0
	for _, a := range annotations {
		out = append(out, src[copied:a.mark]...)
		for i := a.mark; i < a.end; {
			r, size := utf8.DecodeRune(src[i:])
			switch {
			case r != '\n' && r != '\r':
				out = append(out, ' ')
			case a.site != parameter && (r == '\r' || src[i-1] != '\r'):
				out = append(out, '\\', byte(r))
			default:
				out = append(out, byte(r))
			}
			i += size
		}
		copied = a.end
	}
	return append(out, src[copied:]...)
}
