// Package parsecompat explains narrow literal syntax limitations in the
// buildtools parser used by several Sky tools.
package parsecompat

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazel-contrib/buildtools/v10/build"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/fstring"
)

// UnsupportedError preserves the original parser error and identifies the
// first unsupported token. Line and columns are one-based rune positions;
// EndColumn stops at the first physical line.
type UnsupportedError struct {
	Cause                   error
	Syntax                  string
	Line, Column, EndColumn int
}

func (e *UnsupportedError) Error() string {
	if e.Syntax == fString {
		return fmt.Sprintf("%v (buildtools cannot read f-strings, an extension that is not in the Starlark spec)", e.Cause)
	}
	return fmt.Sprintf("%v (unsupported generic Starlark syntax in buildtools: %s)", e.Cause, e.Syntax)
}
func (e *UnsupportedError) Unwrap() error { return e.Cause }

const fString = "f-string"

// FStrings reports whether err says that buildtools cannot read f-strings.
func FStrings(err error) bool {
	var unsupported *UnsupportedError
	return errors.As(err, &unsupported) && unsupported.Syntax == fString
}

// DiagnoseFStrings returns err unchanged unless buildtools can read the file when it
// has other expressions in the place of its f-strings. F-strings are an extension, not
// in the Starlark spec: see package fstring.
func DiagnoseFStrings(path string, src []byte, err error, parse func(string, []byte) (*build.File, error)) error {
	if err == nil {
		return nil
	}
	file, rewriteErr := fstring.Rewrite(path, src)
	if rewriteErr != nil || len(file.FStrings) == 0 {
		return err
	}
	if _, parseErr := parse(path, file.Src); parseErr != nil {
		return err
	}
	first := file.FStrings[0]
	return &UnsupportedError{Cause: err, Syntax: fString, Line: int(first.Pos.Line), Column: int(first.Pos.Col), EndColumn: int(first.Pos.Col) + first.Quote - first.Start}
}

// Diagnose returns err unchanged unless replacing recognized, conservatively
// validated literal tokens makes buildtools parsing succeed. It does not claim
// to validate the entire input according to a particular Starlark runtime.
func Diagnose(path string, src []byte, err error) error {
	if err == nil || filepath.Ext(path) != ".star" {
		return err
	}
	tokens, diagnostics := lexer.Lex(src)
	if len(diagnostics) != 0 {
		return err
	}
	shadow := bytes.Clone(src)
	opts := syntax.FileOptions{}
	var kinds []string
	var first *lexer.Token
	for i := range tokens {
		tok := &tokens[i]
		kind := ""
		switch tok.Kind {
		case cstsyntax.KindBytes:
			if _, parseErr := opts.ParseExpr(path, tok.Text, 0); parseErr != nil {
				continue
			}
			kind = "bytes literal"
			prefix := strings.IndexAny(tok.Text, "\\\"'")
			if prefix <= 0 || tok.Span.Start < 0 || tok.Span.Start+prefix > len(shadow) {
				continue
			}
			if tok.Span.End > len(shadow) || tok.Span.End <= tok.Span.Start+prefix {
				continue
			}
			// Slide the ordinary string left and pad its end. This also
			// handles a bytes literal at the beginning of a statement.
			copy(shadow[tok.Span.Start:tok.Span.End-prefix], src[tok.Span.Start+prefix:tok.Span.End])
			for j := tok.Span.End - prefix; j < tok.Span.End; j++ {
				shadow[j] = ' '
			}
		case cstsyntax.KindFloat:
			if !strings.Contains(strings.ToLower(tok.Text), ".e") {
				continue
			}
			if _, parseErr := opts.ParseExpr(path, tok.Text, 0); parseErr != nil {
				continue
			}
			kind = "floating-point exponent without fractional digits"
			if tok.Span.Start < 0 || tok.Span.End > len(shadow) || tok.Span.End <= tok.Span.Start {
				continue
			}
			shadow[tok.Span.Start] = '0'
			for j := tok.Span.Start + 1; j < tok.Span.End; j++ {
				shadow[j] = ' '
			}
		default:
			continue
		}
		if first == nil {
			first = tok
		}
		if !contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	if first == nil {
		return err
	}
	if _, parseErr := build.ParseDefault(path, joinContinuations(shadow)); parseErr != nil {
		return err
	}
	start := first.Span.Start
	line := bytes.Count(src[:start], []byte("\n")) + 1
	lineStart := bytes.LastIndexByte(src[:start], '\n') + 1
	column := utf8.RuneCount(src[lineStart:start]) + 1
	text := first.Text
	if end := strings.IndexAny(text, "\r\n"); end >= 0 {
		text = text[:end]
	}
	return &UnsupportedError{Cause: err, Syntax: strings.Join(kinds, ", "), Line: line, Column: column, EndColumn: column + utf8.RuneCountInString(text)}
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
