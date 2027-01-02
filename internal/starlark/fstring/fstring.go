// Package fstring helps to parse files with f-strings, such as f"{name}.o".
//
// F-strings are an extension, not in the Starlark spec: they are proposed in
// https://github.com/bazelbuild/starlark/pull/365. starlark-rust has them by
// option (enable_f_strings), and open-source builds of Buck2 switch them on;
// Bazel and starlark-go do not have them. This package follows
// lexer.rs and parser_rd.rs in starlark-rust/starlark_syntax/src of
// facebook/buck2 at 588f3e828a606321a670492562b4f4c7697f2201.
package fstring

import (
	"bytes"
	"cmp"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/escape"
)

// Literal is the place of an f-string that is not inside another one.
type Literal struct {
	Start, Quote, End int             // byte offsets of the prefix, the first quote and the end
	Pos, EndPos       syntax.Position // EndPos is not valid for the one with an error
}

// Find returns the f-strings of src up to the first error in one.
func Find(src []byte) []Literal {
	_, literals, _ := rewrite("", src)
	return literals
}

// At returns the f-string of src that has a position, or ends there.
func At(src []byte, pos syntax.Position) (Literal, bool) {
	for _, l := range Find(src) {
		if !placeOf(pos).before(placeOf(l.Pos)) && (!l.EndPos.IsValid() || !placeOf(l.EndPos).before(placeOf(pos))) {
			return l, true
		}
	}
	return Literal{}, false
}

// File is a source without f-strings.
type File struct {
	// Src has a call in the place of each f-string: f"a {b} c {d}" becomes
	// f([  b   ,  d ]). Every character that stays has its line and column.
	Src []byte
	// FStrings are the f-strings that are not inside another one, in order.
	FStrings []Literal

	calls map[place]int32 // the start of each call, and the length of the prefix
	ends  map[place]end   // of the fields: the "," or "]" that Src has for each
}

// end is where the expression of a field ends.
type end struct {
	pos  syntax.Position // of char
	char byte            // "}" or "!"
}

type place struct{ line, col int32 }

func placeOf(pos syntax.Position) place { return place{pos.Line, pos.Col} }

func (p place) before(q place) bool { return p.line < q.line || p.line == q.line && p.col < q.col }

// Rewrite returns the file for src. Its error is a [syntax.Error].
func Rewrite(filename string, src []byte) (*File, error) {
	file, _, err := rewrite(filename, src)
	return file, err
}

func rewrite(filename string, src []byte) (*File, []Literal, error) {
	if !bytes.Contains(src, []byte(`f"`)) && !bytes.Contains(src, []byte(`f'`)) && !bytes.Contains(src, []byte(`fr"`)) && !bytes.Contains(src, []byte(`fr'`)) {
		return &File{Src: src}, nil, nil
	}
	s := &scanner{filename: filename, src: src, line: 1, col: 1, calls: make(map[place]int32), ends: make(map[place]end)}
	s.code(false)
	if s.err != nil {
		return nil, s.literals, s.err
	}
	if len(s.calls) == 0 {
		return &File{Src: src}, nil, nil
	}
	s.keep(len(src))
	return &File{Src: s.out, FStrings: s.literals, calls: s.calls, ends: s.ends}, s.literals, nil
}

// IsFString reports whether an f-string starts at a position.
func (file *File) IsFString(pos syntax.Position) bool { return file.calls[placeOf(pos)] > 0 }

// Restore turns the calls in f, the syntax tree of Src, into nodes that do not
// use the name "f". It reports an f-string where none can be.
func (file *File) Restore(f *syntax.File) error {
	if len(file.calls) == 0 {
		return nil
	}
	left := maps.Clone(file.calls)
	var wrong error
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.AssignStmt:
			wrong = cmp.Or(wrong, file.assigned(n.LHS))
		case *syntax.ForStmt:
			wrong = cmp.Or(wrong, file.assigned(n.Vars))
		case *syntax.ForClause:
			wrong = cmp.Or(wrong, file.assigned(n.Vars))
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		id, ok := call.Fn.(*syntax.Ident)
		if !ok {
			return true
		}
		if left[placeOf(id.NamePos)] == 0 {
			return true
		}
		delete(left, placeOf(id.NamePos))
		if len(call.Args) == 1 {
			// The scanner takes "1for" for one word. For the parser it is two.
			if c, ok := call.Args[0].(*syntax.Comprehension); ok && wrong == nil {
				wrong = syntax.Error{Pos: c.Clauses[0].(*syntax.ForClause).For, Msg: gotFor}
			}
		}
		call.Fn = &syntax.Literal{Token: syntax.STRING, TokenPos: id.NamePos, Raw: `""`, Value: ""}
		return true
	})
	if wrong != nil {
		return wrong
	}
	if len(left) == 0 {
		return nil
	}
	first := slices.MinFunc(slices.Collect(maps.Keys(left)), func(a, b place) int {
		return cmp.Or(cmp.Compare(a.line, b.line), cmp.Compare(a.col, b.col))
	})
	filename := f.Path
	return syntax.Error{Pos: syntax.MakePosition(&filename, first.line, first.col), Msg: notHere}
}

// assigned returns an error for the first f-string that gets a value in target.
func (file *File) assigned(target syntax.Expr) error {
	var parts []syntax.Expr
	switch t := target.(type) {
	case *syntax.ParenExpr:
		parts = []syntax.Expr{t.X}
	case *syntax.TupleExpr:
		parts = t.List
	case *syntax.ListExpr:
		parts = t.List
	case *syntax.CallExpr:
		if id, ok := t.Fn.(*syntax.Ident); ok && file.IsFString(id.NamePos) {
			return syntax.Error{Pos: id.NamePos, Msg: "can't assign to an f-string"}
		}
	}
	for _, part := range parts {
		if err := file.assigned(part); err != nil {
			return err
		}
	}
	return nil
}

const (
	notHere         = "an f-string is not allowed here"
	gotFor          = "got for, want '}' of the f-string"
	tooDeep         = "f-string nesting depth exceeds limit"
	maxFStringDepth = 64
)

// Explain returns an error of go.starlark.net for Src in the words of the source,
// which has no calls and brackets around the expressions.
func (file *File) Explain(err error) error {
	e, ok := err.(syntax.Error)
	if !ok || len(file.calls) == 0 {
		return err
	}
	at := placeOf(e.Pos)
	for before := int32(1); before <= 3; before++ {
		if length := file.calls[place{at.line, at.col - before}]; length > 0 && before <= length+1 {
			// The error is about "f" or "fr", or the "(" behind it.
			e.Pos.Col -= before
			e.Msg = notHere
			return e
		}
	}
	inside := slices.ContainsFunc(file.FStrings, func(l Literal) bool {
		return placeOf(l.Pos).before(at) && at.before(placeOf(l.EndPos))
	})
	if !inside {
		return e
	}
	got, want, _ := strings.Cut(e.Msg, ", want ")
	// The brackets and commas that the parser wants can be those of Src.
	if strings.ContainsAny(want, "()[],") {
		want = ""
	}
	if want != "primary expression" {
		at.col-- // the parser gives the place behind the token
	}
	if end, ok := file.ends[at]; ok && (got == "got ','" || got == "got ']'") {
		e.Pos, got = end.pos, "got '"+string(end.char)+"' of the f-string"
	} else if want == "" {
		got += " in an f-string"
	}
	e.Msg = got
	if want != "" {
		e.Msg += ", want " + want
	}
	return e
}

// scanner copies src to out and replaces the f-strings.
type scanner struct {
	filename string
	src      []byte
	pos      int // the next byte to look at

	out       []byte
	copied    int   // the bytes of src that out has
	line, col int32 // of copied, as go.starlark.net counts them

	depth    int // of f-strings
	literals []Literal
	calls    map[place]int32
	ends     map[place]end
	err      error
}

// move advances over the bytes before end. It writes them, or a space for each
// character that ends no line, to out.
func (s *scanner) move(end int, blank bool) {
	for s.copied < end {
		r, size := utf8.DecodeRune(s.src[s.copied:])
		if blank && r != '\n' && r != '\r' {
			s.out = append(s.out, ' ')
		} else {
			s.out = append(s.out, s.src[s.copied:s.copied+size]...)
		}
		s.copied += size
		switch {
		case r == '\r' && s.copied < len(s.src) && s.src[s.copied] == '\n':
			// The "\n" ends the line.
		case r == '\n' || r == '\r':
			s.line++
			s.col = 1
		default:
			s.col++
		}
	}
}

func (s *scanner) keep(end int)  { s.move(end, false) }
func (s *scanner) blank(end int) { s.move(end, true) }

// write puts text in the place of as many ASCII characters.
func (s *scanner) write(text string) {
	s.out = append(s.out, text...)
	s.copied += len(text)
	s.col += int32(len(text))
}

func (s *scanner) position() syntax.Position {
	return syntax.MakePosition(&s.filename, s.line, s.col)
}

// fail reports an error at an offset that is not copied yet.
func (s *scanner) fail(offset int, msg string) {
	if s.err == nil {
		s.keep(offset)
		s.err = syntax.Error{Pos: s.position(), Msg: msg}
	}
}

func (s *scanner) byteAt(offset int) byte {
	if offset < len(s.src) {
		return s.src[offset]
	}
	return 0
}

// code scans up to the end of src or, in a replacement field, up to its "}" or
// "!". It reports whether it got there. It stops early at an error, which
// go.starlark.net reports outside of a field.
func (s *scanner) code(field bool) bool {
	depth := 0
	for s.pos < len(s.src) && s.err == nil {
		switch c := s.src[s.pos]; {
		case c == '#':
			s.skipComment()
		case c == '"' || c == '\'':
			if !s.skipString() {
				return false
			}
		case c == '_' || c >= utf8.RuneSelf || unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c)):
			start := s.pos
			for s.pos < len(s.src) {
				r, size := utf8.DecodeRune(s.src[s.pos:])
				if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) && s.src[s.pos] < utf8.RuneSelf {
					break
				}
				s.pos += size
			}
			word := string(s.src[start:s.pos])
			if word == "for" && field && depth == 0 {
				s.fail(start, gotFor)
				return false
			}
			if quote := s.byteAt(s.pos); (quote == '"' || quote == '\'') && (word == "f" || word == "fr") {
				s.literal(start)
			}
		case depth == 0 && field && (c == '}' || c == '!' && s.byteAt(s.pos+1) != '='):
			return true
		case depth == 0 && field && (c == ',' || c == ')' || c == ']'):
			s.fail(s.pos, "got '"+string(rune(c))+"', want '}' of the f-string")
		case c == '(' || c == '[' || c == '{':
			depth++
			s.pos++
		case c == ')' || c == ']' || c == '}':
			depth--
			s.pos++
		default:
			s.pos++
		}
	}
	return s.err == nil && !field
}

// quotes returns the opening quotes at an offset, which are as the closing ones.
func (s *scanner) quotes(offset int) string {
	quote := s.src[offset]
	if s.byteAt(offset+1) == quote && s.byteAt(offset+2) == quote {
		return string(s.src[offset : offset+3])
	}
	return string(quote)
}

// skipEscape skips a backslash and the character behind it, also in a raw string.
func (s *scanner) skipEscape() {
	s.pos++
	if s.byteAt(s.pos) == '\r' && s.byteAt(s.pos+1) == '\n' {
		s.pos++
	}
	s.pos = min(s.pos+1, len(s.src))
}

// skipString skips a string that is no f-string. It reports whether it ends.
func (s *scanner) skipString() bool {
	quotes := s.quotes(s.pos)
	s.pos += len(quotes)
	for s.pos < len(s.src) {
		switch c := s.src[s.pos]; {
		case c == '\\':
			s.skipEscape()
		case bytes.HasPrefix(s.src[s.pos:], []byte(quotes)):
			s.pos += len(quotes)
			return true
		case c == '\n' && len(quotes) == 1:
			return false
		default:
			s.pos++
		}
	}
	return false
}

// literal replaces the f-string whose prefix starts at an offset and ends at pos.
func (s *scanner) literal(start int) {
	s.keep(start)
	pos, quote := s.position(), s.pos
	if s.depth >= maxFStringDepth {
		s.failAt(pos, tooDeep)
		return
	}
	s.calls[placeOf(pos)] = int32(quote - start)
	quotes := s.quotes(quote)
	if s.depth == 0 {
		s.literals = append(s.literals, Literal{Start: start, Quote: quote, End: len(s.src), Pos: pos})
	}
	s.depth++
	defer func() { s.depth-- }()
	raw := quote-start == 2
	s.keep(quote)
	s.write("(")
	s.pos += len(quotes)

	fields := 0
	var last end
	text := []byte(quotes) // a string with the text around the fields
	for part := s.pos; ; {
		if s.pos >= len(s.src) || s.src[s.pos] == '\n' && len(quotes) == 1 {
			s.failAt(pos, "unfinished f-string")
			return
		}
		switch c := s.src[s.pos]; {
		case c == '\\':
			s.skipEscape()
		case bytes.HasPrefix(s.src[s.pos:], []byte(quotes)):
			text = append(append(text, s.src[part:s.pos]...), quotes...)
			if !raw {
				masked, _ := escape.Mask(text, escape.Buck2)
				if _, err := (&syntax.FileOptions{}).ParseExpr(s.filename, masked, 0); err != nil {
					msg := err.Error()
					if e, ok := err.(syntax.Error); ok {
						msg = e.Msg
					}
					s.failAt(pos, msg)
					return
				}
			}
			s.pos += len(quotes)
			if fields > 0 {
				s.ends[placeOf(s.position())] = last
				s.write("]") // for the "}" or "!" behind the last expression
			}
			s.blank(s.pos - 1)
			s.write(")")
			if s.depth == 1 {
				l := &s.literals[len(s.literals)-1]
				l.End, l.EndPos = s.pos, s.position()
			}
			return
		case (c == '{' || c == '}') && s.byteAt(s.pos+1) == c:
			s.pos += 2
		case c == '}':
			s.fail(s.pos, "single '}' in an f-string, use '}}' for the character")
			return
		case c == '{':
			text = append(append(text, s.src[part:s.pos]...), '{')
			s.blank(s.pos)
			brace := s.position()
			if fields == 0 {
				s.write("[")
			} else {
				s.ends[placeOf(brace)] = last
				s.write(",")
			}
			fields++
			if last = s.field(brace); s.err != nil {
				return
			}
			part = s.pos
		default:
			s.pos++
		}
	}
}

// field copies the expression between "{" and "}", without a conversion such as
// "!r", and moves pos behind the "}". It returns the end of the expression.
func (s *scanner) field(brace syntax.Position) end {
	s.pos++
	start := s.pos
	if !s.code(true) {
		s.failAt(brace, "the '{' of the f-string has no '}'")
		return end{}
	}
	if len(bytes.TrimSpace(s.src[start:s.pos])) == 0 {
		s.failAt(brace, "no expression between '{' and '}' of the f-string")
		return end{}
	}
	s.keep(s.pos)
	last := end{s.position(), s.src[s.pos]}
	if last.char == '!' {
		s.pos++
		s.skipBlank()
		name := s.byteAt(s.pos)
		s.pos++
		s.skipBlank()
		if name != 's' && name != 'r' || s.byteAt(s.pos) != '}' {
			s.failAt(last.pos, "want 's' or 'r' and '}' behind the '!' of the f-string")
			return end{}
		}
	}
	s.pos++
	return last
}

// skipBlank skips blanks, line breaks and comments in a field.
func (s *scanner) skipBlank() {
	for s.pos < len(s.src) {
		switch rest := s.src[s.pos:]; {
		case rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\r' || rest[0] == '\n':
			s.pos++
		case bytes.HasPrefix(rest, []byte("\\\n")) || bytes.HasPrefix(rest, []byte("\\\r\n")):
			s.pos += 2
		case rest[0] == '#':
			s.skipComment()
		default:
			return
		}
	}
}

func (s *scanner) skipComment() {
	for s.pos < len(s.src) && s.src[s.pos] != '\n' && s.src[s.pos] != '\r' {
		s.pos++
	}
}

// failAt reports an error at a position.
func (s *scanner) failAt(pos syntax.Position, msg string) {
	if s.err == nil {
		s.err = syntax.Error{Pos: pos, Msg: msg}
	}
}
