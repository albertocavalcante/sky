// Package annotation reads type annotations. They are an extension, not in the Starlark
// spec: proposed in https://github.com/bazelbuild/starlark/pull/362. The parser of
// go.starlark.net knows only a part of their syntax, and its resolver knows none.
//
// An annotation stands behind a parameter ("x: int"), a parameter list
// ("-> int") or the target of an assignment ("x: int = 1").
//
// Two implementations have them, with different rules and syntax:
//
//   - starlark-rust, of Buck2, accepts only what is a type: see parser_rd.rs and
//     type_expr.rs in starlark-rust/starlark_syntax/src/syntax of facebook/buck2 at
//     588f3e828a606321a670492562b4f4c7697f2201.
//   - Bazel accepts any expression as a type and does not look up the names in it,
//     unless type checking is on. It has more type syntax, see [Bazel]. See Parser.java
//     and Resolver.java in src/main/java/net/starlark/java/syntax, and
//     BzlCompileFunction.java, of bazelbuild/bazel at 9.4.0.
package annotation

import (
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cst "github.com/albertocavalcante/starlark-cst-go/syntax"
)

// site says where an annotation stands.
type site int

const (
	parameter  site = iota
	result          // of a function
	assignment      // or a declaration without a value
	generic         // the "[T]" of "def f[T](x: T)"
	alias           // "type X = int"
	cast            // the first argument of "cast(int, x)"
)

// annotation is one annotation. Its fields are byte offsets in the source.
type annotation struct {
	site       site
	from       int     // what Erase removes starts here
	mark       int     // the ":" or "->", or where a parser stops
	start, end int     // the type
	owner      int     // the statement that has the annotation
	tokens     []token // the tokens of the type
	name       int     // of a parameter: its name
	bare       bool    // of an assignment: there is no value
}

// token is a token of lexer.Lex without its text and trivia, which take most of its memory.
type token struct {
	Kind cst.Kind
	Span cst.Span
}

func lex(src []byte) []token {
	// About what code needs. A huge file may be one string.
	tokens := make([]token, 0, min(len(src)/5+1, 1<<16))
	for kind, span := range lexer.Spans(src) {
		tokens = append(tokens, token{kind, span})
	}
	return tokens
}

// find returns the annotations of src in source order. It looks at tokens only, so
// src need not be valid. An annotation without a type is not one.
func find(src []byte, rules Rules) []annotation {
	f := finder{tokens: lex(src), src: src, rules: rules}
	for f.kind(0) != cst.KindEOF {
		f.statement()
	}
	return f.found
}

type finder struct {
	tokens []token // ends with KindEOF
	src    []byte
	rules  Rules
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
		if f.rules == Bazel && f.word(0) == "type" && f.kind(1) == cst.KindIdentifier {
			f.alias(owner)
			return
		}
		if f.skip(cst.KindColon, cst.KindAssign) == cst.KindColon {
			f.annotation(assignment, owner, 1, cst.KindAssign, cst.KindColon)
			if n := len(f.found); n > 0 && f.found[n-1].owner == owner && f.kind(0) != cst.KindAssign {
				f.found[n-1].bare = true
			}
		}
		for !endsStatement(f.kind(0)) {
			f.next++
		}
	}
}

// word returns the text of an identifier ahead, or "".
func (f *finder) word(ahead int) string {
	if f.kind(ahead) != cst.KindIdentifier {
		return ""
	}
	span := f.tokens[f.next+ahead].Span
	return string(f.src[span.Start:span.End])
}

// alias reads "type X = int" or "type X[T] = int".
func (f *finder) alias(owner int) {
	a := annotation{site: alias, from: owner, mark: f.tokens[f.next+1].Span.Start, owner: owner}
	f.next += 2
	f.generics()
	if f.kind(0) != cst.KindAssign {
		return
	}
	f.next++
	first := f.next
	f.skip()
	f.add(a, first)
}

// generics skips a list of type parameters such as "[T, U]", if there is one.
func (f *finder) generics() {
	if f.kind(0) != cst.KindLBracket {
		return
	}
	i := 1
	for f.kind(i) == cst.KindIdentifier {
		i++
		if f.kind(i) != cst.KindComma {
			break
		}
		i++
	}
	if i > 1 && f.kind(i) == cst.KindRBracket {
		f.next += i + 1
	}
}

// function reads the header of a def statement up to its last colon.
func (f *finder) function(owner int) {
	f.next++
	if f.kind(0) != cst.KindIdentifier {
		return
	}
	f.next++
	if f.rules == Bazel {
		first := f.next
		f.generics()
		start := f.tokens[first].Span.Start
		f.add(annotation{site: generic, from: start, mark: start, owner: owner}, first)
	}
	if f.kind(0) != cst.KindLParen {
		return
	}
	f.next++
	for f.kind(0) != cst.KindRParen {
		if k := f.kind(0); k == cst.KindStar || k == cst.KindStarStar {
			f.next++
		}
		if f.kind(0) == cst.KindIdentifier && f.kind(1) == cst.KindColon {
			name := f.tokens[f.next].Span.Start
			f.next++
			n := len(f.found)
			f.annotation(parameter, owner, 1, cst.KindAssign, cst.KindComma)
			if len(f.found) > n {
				f.found[n].name = name
			}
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
	if f.kind(0) == cst.KindArrow {
		f.annotation(result, owner, 1, cst.KindColon)
	}
	if f.kind(0) == cst.KindColon {
		f.next++
	}
}

// annotation reads a mark of the given number of tokens and the type behind it,
// which goes up to one of the stop kinds.
func (f *finder) annotation(at site, owner, mark int, stop ...cst.Kind) {
	start := f.tokens[f.next].Span.Start
	a := annotation{site: at, from: start, mark: start, owner: owner}
	f.next += mark
	first := f.next
	f.skip(stop...)
	f.add(a, first)
}

// add adds an annotation whose type is what was read since the token first.
func (f *finder) add(a annotation, first int) {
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
func Erase(src []byte, rules Rules) []byte { return erase(src, find(src, rules)) }

func erase(src []byte, annotations []annotation) []byte {
	if len(annotations) == 0 {
		return src
	}
	out := make([]byte, 0, len(src)+8)
	copied := 0
	for _, a := range annotations {
		out = append(out, src[copied:a.from]...)
		if a.site == alias { // some statement has to stay
			out = append(out, "pass"...)
			a.from += len("pass")
		}
		for i := a.from; i < a.end; {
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
