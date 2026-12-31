package parsecompat

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
)

// Parse parses src as a file of type t. It is like the parsers of buildtools, and
// also reads a backslash in front of "\r\n", which they refuse, and two things more
// that they refuse since version 10:
//
//   - cast and isinstance as names. Bazel reserves them, but the Starlark spec does
//     not. See https://github.com/bazelbuild/starlark/blob/master/spec.md#lexical-elements.
//   - A type that is another expression, as in x: [str, None] or x: "a.B", which
//     Buck2 code has. Bazel accepts any expression here with its default flags.
func Parse(t build.FileType, path string, src []byte) (*build.File, error) {
	f, err := parseDefault(path, src)
	if err != nil {
		f, err = parseMasked(path, src, err)
	}
	if err != nil {
		return nil, err
	}
	f.Type = t
	return f, nil
}

// Parser returns Parse for files of type t.
func Parser(t build.FileType) func(string, []byte) (*build.File, error) {
	return func(path string, src []byte) (*build.File, error) { return Parse(t, path, src) }
}

// joinContinuations returns src, or a copy that buildtools can read in which each
// line continuation "\\\r\n" is "\r\\\n": it takes "\r" for a space. Lines and byte
// offsets stay as they are, and so do strings and comments.
//
// The lexer here ends a line, and so a string or comment, at a "\r" alone, which
// buildtools does not. In a source that has one, nothing is rewritten.
func joinContinuations(src []byte) []byte {
	continuation := []byte("\\\r\n")
	if !bytes.Contains(src, continuation) || hasLoneCR(src) {
		return src
	}
	out := bytes.Clone(src)
	tokens, _ := lexer.Lex(src)
	replace := func(at int, trivia []cstsyntax.Trivia) {
		for _, t := range trivia {
			if t.Kind() == cstsyntax.TriviaContinuation && bytes.HasPrefix(src[at:], continuation) {
				copy(out[at:], "\r\\\n")
			}
			at += len(t.Text())
		}
	}
	for _, token := range tokens {
		leading := 0
		for _, t := range token.Leading {
			leading += len(t.Text())
		}
		replace(token.Span.Start-leading, token.Leading)
		replace(token.Span.End, token.Trailing)
	}
	return out
}

// hasLoneCR reports whether src has a "\r" without "\n" after it.
func hasLoneCR(src []byte) bool {
	return bytes.Count(src, []byte("\r")) != bytes.Count(src, []byte("\r\n"))
}

// parseMasked parses src with other text of the same length for what buildtools
// refuses, and puts the original into the tree. err is the error for src.
func parseMasked(path string, src []byte, err error) (*build.File, error) {
	// A lone "\r" ends a comment, a string or a type for the lexer that finds what to
	// mask, but not for buildtools, so a mask could cover or lose other text.
	if hasLoneCR(src) {
		return nil, err
	}
	// With the names masked, a cast to a type with "..." does not parse.
	attempts := []masks{{}}
	if names := maskNames(src); len(names) > 0 {
		attempts = append(attempts, names)
	}
	for _, names := range attempts {
		code := names.hide(src)
		code, types := maskTypes(path, code)
		if len(names)+len(types) == 0 {
			continue
		}
		f, maskedErr := parseDefault(path, code)
		if maskedErr != nil {
			err = later(err, maskedErr, code, src)
			continue
		}
		if restoreTypes(f, types) && names.restore(f) {
			return f, nil
		}
	}
	return nil, err
}

// later returns the error that is further down in the file. The other one can be about
// syntax that the masks hide.
func later(err, masked error, code, src []byte) error {
	var first, second build.ParseError
	if !errors.As(err, &first) || !errors.As(masked, &second) || second.Pos.Byte <= first.Pos.Byte {
		return err
	}
	// Do not show a mask to the user.
	from := bytes.LastIndexByte(code[:min(second.Pos.Byte, len(code))], '\n') + 1
	to := len(code)
	if i := bytes.IndexByte(code[from:], '\n'); i >= 0 {
		to = from + i
	}
	if !bytes.Equal(code[from:to], src[from:to]) {
		return err
	}
	return masked
}

// masks maps a reserved word to the name that stands for it.
type masks []struct {
	word, name string
	at         []int // the offsets of the word
}

func maskNames(src []byte) masks {
	var found masks
	for _, word := range []string{"cast", "isinstance"} {
		if !bytes.Contains(src, []byte(word)) {
			continue
		}
		var at []int
		tokens, _ := lexer.Lex(src)
		for _, token := range tokens {
			if token.Kind == cstsyntax.KindIdentifier && string(src[token.Span.Start:token.Span.End]) == word &&
				wholeName(src, token.Span.Start, token.Span.End) {
				at = append(at, token.Span.Start)
			}
		}
		if len(at) == 0 {
			continue
		}
		for i := range 1000 {
			name := fmt.Sprintf("_%0*d", len(word)-1, i)
			if !bytes.Contains(src, []byte(name)) {
				found = append(found, struct {
					word, name string
					at         []int
				}{word, name, at})
				break
			}
		}
	}
	return found
}

// wholeName reports whether src[start:end] is a whole name for buildtools. The
// lexer here splits what buildtools reads as one name, as in "€cast" and "1cast".
func wholeName(src []byte, start, end int) bool {
	part := func(c byte) bool {
		// buildtools takes every rune that is not ASCII, and every invalid byte, for a letter.
		return c >= utf8.RuneSelf || c == '_' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
	}
	return (start == 0 || !part(src[start-1])) && (end == len(src) || !part(src[end]))
}

func (m masks) hide(src []byte) []byte {
	if len(m) == 0 {
		return src
	}
	src = bytes.Clone(src)
	for _, mask := range m {
		for _, at := range mask.at {
			copy(src[at:], mask.name)
		}
	}
	return src
}

// restore puts the words back into the tree. It reports whether each mask is a name
// there: one in a comment, a string or a number would change the file.
func (m masks) restore(f *build.File) bool {
	if len(m) == 0 {
		return true
	}
	hidden := 0
	for _, mask := range m {
		hidden += len(mask.at)
	}
	put := func(name *string) {
		for _, mask := range m {
			if *name == mask.name {
				*name = mask.word
				hidden--
			}
		}
	}
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		switch e := e.(type) {
		case *build.Ident:
			put(&e.Name)
		case *build.DotExpr:
			put(&e.Name)
		case *build.DefStmt:
			put(&e.Name)
		}
	})
	return hidden == 0
}

// maskTypes replaces each type that buildtools refuses by a name. It returns the
// trees of these types by the offset where they start.
func maskTypes(path string, src []byte) ([]byte, map[int]build.Expr) {
	var types map[int]build.Expr
	code := src
	for _, span := range annotation.Spans(src) {
		text := src[span.Start:span.End]
		if _, err := parseDefault(path, []byte("_: "+string(text)+"\n")); err == nil {
			continue
		}
		typ := parseType(path, src, span)
		if typ == nil {
			continue
		}
		mask, ok := typeMask(text)
		if !ok {
			continue
		}
		if types == nil {
			types = make(map[int]build.Expr)
			code = bytes.Clone(src)
		}
		types[span.Start] = typ
		copy(code[span.Start:], mask)
	}
	return code, types
}

// parseType parses a type as an expression, or returns nil if it is none.
func parseType(path string, src []byte, span annotation.Span) build.Expr {
	// buildtools alone also reads numbers such as 01, which are not Starlark.
	if annotation.CheckType(src[span.Start:span.End]) != nil {
		return nil
	}
	// The parentheses allow a type with line breaks.
	f, err := parseDefault(path, []byte("("+string(src[span.Start:span.End])+"\n)"))
	if err != nil || len(f.Stmt) != 1 {
		return nil
	}
	paren, ok := f.Stmt[0].(*build.ParenExpr)
	if !ok || hasComments(paren) || hasComments(&paren.End) {
		return nil
	}
	lineStart := bytes.LastIndexByte(src[:span.Start], '\n') + 1
	shift(reflect.ValueOf(&paren.X), build.Position{
		Line:     bytes.Count(src[:span.Start], []byte("\n")),
		LineRune: utf8.RuneCount(src[lineStart:span.Start]) - 1,
		Byte:     span.Start - 1,
	}, make(map[any]bool))
	return paren.X
}

func hasComments(e build.Expr) bool {
	c := e.Comment()
	return len(c.Before)+len(c.Suffix)+len(c.After) > 0
}

// shift moves every position in the tree v by the given distance. The columns only
// change on the first line.
func shift(v reflect.Value, by build.Position, seen map[any]bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() && !seen[v.Interface()] {
			seen[v.Interface()] = true
			shift(v.Elem(), by, seen)
		}
	case reflect.Interface:
		if !v.IsNil() {
			shift(v.Elem(), by, seen)
		}
	case reflect.Slice:
		for i := range v.Len() {
			shift(v.Index(i), by, seen)
		}
	case reflect.Struct:
		if pos, ok := v.Addr().Interface().(*build.Position); ok {
			if pos.Line == 0 {
				return // not set
			}
			if pos.Line == 1 {
				pos.LineRune += by.LineRune
			}
			pos.Line += by.Line
			pos.Byte += by.Byte
			return
		}
		for i := range v.NumField() {
			shift(v.Field(i), by, seen)
		}
	}
}

// typeMask returns a name as long as the type text, in parentheses if it has line
// breaks.
func typeMask(text []byte) (string, bool) {
	broken := bytes.ContainsAny(text, "\r\n")
	named := false
	var mask strings.Builder
	for i, r := range string(text) {
		size := utf8.RuneLen(r)
		switch {
		case r == '\r' || r == '\n':
			mask.WriteRune(r)
		case broken && i == 0:
			mask.WriteByte('(')
		case broken && i+size == len(text):
			mask.WriteByte(')')
		case !broken && r >= utf8.RuneSelf && r != utf8.RuneError:
			mask.WriteRune(r) // buildtools takes it for a letter, and it keeps the columns
		case broken && named:
			mask.WriteString(strings.Repeat(" ", size))
		default:
			named = true
			mask.WriteString(strings.Repeat("_", size))
		}
	}
	return mask.String(), named && mask.Len() == len(text)
}

// restoreTypes puts the types into the tree. It reports whether each has a place.
func restoreTypes(f *build.File, types map[int]build.Expr) bool {
	if len(types) == 0 {
		return true
	}
	placed := 0
	put := func(place *build.Expr) {
		if *place == nil {
			return
		}
		start, _ := (*place).Span()
		typ := types[start.Byte]
		if typ == nil {
			return
		}
		placed++
		mask, comments := (*place).Comment(), typ.Comment()
		comments.Before = append(mask.Before, comments.Before...)
		comments.Suffix = append(comments.Suffix, mask.Suffix...)
		comments.After = append(comments.After, mask.After...)
		*place = typ
	}
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		switch e := e.(type) {
		case *build.TypedIdent:
			put(&e.Type)
		case *build.DefStmt:
			put(&e.Type)
		}
	})
	return placed == len(types)
}
