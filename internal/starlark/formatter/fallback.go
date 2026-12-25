package formatter

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
)

// defaultEngine is Buildtools, except for a plain file that go.starlark.net
// accepts and the buildtools parser cannot read. It can have syntax of the
// Starlark spec, such as a bytes literal, or an extension of go.starlark.net:
// tab indentation, which the spec forbids, or while if the dialect allows it (see
// AllowWhile). Go hosts run them.
// CST formats such a file. It keeps the layout, with its tabs, and cleans only
// line ends and blank lines.
type defaultEngine struct{ while bool } // see AllowWhile

func (defaultEngine) Name() string { return Buildtools.Name() }

func (e defaultEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	out, _, err := e.format(src, path, kind)
	return out, err
}

// format also returns a note for the user if the layout was not formatted.
func (e defaultEngine) format(src []byte, path string, kind filekind.Kind) (out []byte, note string, err error) {
	out, err = Buildtools.Format(src, path, kind)
	if err == nil || loadsFirst(kind) || errors.Is(err, ErrInvalidFormattedOutput) || parsecompat.FStrings(err) || validateSource(src, path) != nil {
		return out, "", err
	}
	code, marked := bytes.CutPrefix(src, byteOrderMark)
	// The CST parser accepts some programs that no host runs, so
	// go.starlark.net decides.
	if _, parseErr := annotation.Parse(&syntax.FileOptions{}, path, code, 0, annotation.Buck2); parseErr != nil {
		return nil, "", fmt.Errorf("parsing %s: %w", path, atToken(code, parseErr))
	}
	light, lightErr := cstEngine{while: e.while, light: true}.Format(code, path, kind)
	if lightErr != nil {
		return nil, "", lightErr
	}
	if marked {
		light = append(bytes.Clone(byteOrderMark), light...)
	}
	// Clean line ends can be all that buildtools needs. Without this, a second
	// run would change the file again.
	full, err := Buildtools.Format(light, path, kind)
	if err == nil || errors.Is(err, ErrInvalidFormattedOutput) {
		return full, "", err
	}
	return light, lightNote(light, err), nil
}

// atToken moves an error of go.starlark.net about an unexpected token to the
// start of the token. Some of its errors have the position of the end.
func atToken(src []byte, err error) error {
	e, ok := err.(syntax.Error)
	if !ok {
		return err
	}
	got, ok := strings.CutPrefix(e.Msg, "got ")
	got, _, _ = strings.Cut(got, ", want ")
	if !ok {
		return err
	}
	tokens, _ := lexer.Lex(src)
	for _, token := range tokens {
		if token.Text == "" || !isToken(token, got) {
			continue
		}
		start := token.Span.Start
		if token.Kind == cstsyntax.KindFString {
			// go.starlark.net reads the prefix as a name, and the string can end
			// at a quote in the braces.
			start += strings.IndexAny(token.Text, "\"'")
		}
		line, column := position(src, start)
		if line == int(e.Pos.Line) && column == int(e.Pos.Col) {
			return err
		}
		endLine, endColumn := position(src, token.Span.End)
		atEnd := endLine == int(e.Pos.Line) && endColumn == int(e.Pos.Col)
		inside := token.Kind == cstsyntax.KindFString && isBetween(e.Pos, line, column, endLine, endColumn)
		if atEnd || inside {
			e.Pos.Line, e.Pos.Col = int32(line), int32(column)
			return e
		}
	}
	return err
}

// isBetween reports whether pos is after the first position and before the second.
func isBetween(pos syntax.Position, line, column, endLine, endColumn int) bool {
	l, c := int(pos.Line), int(pos.Col)
	return (l > line || l == line && c > column) && (l < endLine || l == endLine && c < endColumn)
}

// isToken reports whether go.starlark.net describes the token by this name.
func isToken(token lexer.Token, name string) bool {
	switch name {
	case "identifier":
		return token.Kind == cstsyntax.KindIdentifier
	case "string literal":
		return token.Kind == cstsyntax.KindString || token.Kind == cstsyntax.KindFString
	case "bytes literal":
		return token.Kind == cstsyntax.KindBytes
	case "int literal":
		return token.Kind == cstsyntax.KindInteger
	case "float literal":
		return token.Kind == cstsyntax.KindFloat
	}
	return token.Text == strings.Trim(name, "'")
}

// lightNote says what was formatted and why not more, given the result and the
// error of buildtools for it.
func lightNote(src []byte, err error) string {
	const note = "only spaces at line ends and blank lines were cleaned, because the full formatter cannot read "
	var unsupported *parsecompat.UnsupportedError
	switch {
	case errors.As(parsecompat.Diagnose("x.star", src, err), &unsupported): // it reads only .star
		return note + "a " + unsupported.Syntax
	case hasTabIndentation(src):
		return note + "tab indentation"
	}
	return note + "this file"
}

func hasTabIndentation(src []byte) bool {
	for line := range bytes.SplitSeq(src, []byte("\n")) {
		leading := line[:len(line)-len(bytes.TrimLeft(line, " \t"))]
		if bytes.ContainsRune(leading, '\t') {
			return true
		}
	}
	return false
}
