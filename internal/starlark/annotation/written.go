package annotation

import (
	"cmp"
	"slices"
	"strings"

	cst "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"
)

// NotAllowed starts the message of the parse error for a type annotation in a
// file that may not have one.
const NotAllowed = "type annotations are not allowed"

// Refuse returns err, or says that src has annotations if that is why a parser
// without them failed. files names the kind of file, such as "BUILD files".
func Refuse(filename string, src []byte, err error, files string) error {
	if serr, ok := err.(syntax.Error); ok {
		// The parser stops at an annotation, or behind its colon.
		first, ok := First(filename, src)
		if ok && first.Line == serr.Pos.Line && (first.Col == serr.Pos.Col || first.Col+1 == serr.Pos.Col) {
			return syntax.Error{Pos: first, Msg: NotAllowed + " in " + cmp.Or(files, "this file")}
		}
	}
	return err
}

// Written has the annotations of a source as it writes them, by the position in
// its tree of what they annotate. The zero value has none.
type Written struct {
	texts map[spot]string
	bare  map[place]bool
}

type spot struct {
	site site
	at   place
}

// Read returns the annotations of src, which Parse has accepted.
func Read(filename string, src []byte, rules Rules) Written {
	annotations := find(src, rules)
	// A parameter is found by its name, anything else by its statement.
	offset := func(a annotation) int {
		if a.site == parameter {
			return a.name
		}
		return a.owner
	}
	slices.SortStableFunc(annotations, func(a, b annotation) int { return cmp.Compare(offset(a), offset(b)) })
	w := Written{texts: make(map[spot]string), bare: make(map[place]bool)}
	loc := &locator{filename: filename, src: src, line: 1, col: 1}
	for _, a := range annotations {
		pos := loc.at(offset(a))
		at := place{pos.Line, pos.Col}
		w.texts[spot{a.site, at}] = a.text(src)
		if a.bare {
			w.bare[at] = true
		}
	}
	return w
}

// text is the type as written, without comments and on one line, unless a string
// in it has line breaks of its own.
func (a annotation) text(src []byte) string {
	var b strings.Builder
	for i, tok := range a.tokens {
		if i > 0 && tok.Span.Start > a.tokens[i-1].Span.End && !opens(a.tokens[i-1].Kind) && !closes(tok.Kind) {
			b.WriteByte(' ')
		}
		b.Write(src[tok.Span.Start:tok.Span.End])
	}
	return b.String()
}

func opens(k cst.Kind) bool {
	return k == cst.KindLParen || k == cst.KindLBracket || k == cst.KindLBrace
}

func closes(k cst.Kind) bool {
	return k == cst.KindRParen || k == cst.KindRBracket || k == cst.KindRBrace || k == cst.KindComma
}

func (w Written) at(site site, pos syntax.Position) string {
	return w.texts[spot{site, place{pos.Line, pos.Col}}]
}

// Parameter returns the type of the parameter with its name at pos, or "".
func (w Written) Parameter(pos syntax.Position) string { return w.at(parameter, pos) }

// Result returns the result type of the def statement at pos, or "".
func (w Written) Result(pos syntax.Position) string { return w.at(result, pos) }

// TypeParameters returns the "[T]" of the def statement at pos, or "".
func (w Written) TypeParameters(pos syntax.Position) string { return w.at(generic, pos) }

// Variable returns the type of the assignment or declaration at pos, or "".
func (w Written) Variable(pos syntax.Position) string { return w.at(assignment, pos) }

// Declaration reports whether the statement at pos is a declaration such as
// "x: int", which has no value.
func (w Written) Declaration(pos syntax.Position) bool { return w.bare[place{pos.Line, pos.Col}] }
