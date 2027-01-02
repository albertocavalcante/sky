package parsecompat

import (
	"bytes"
	"errors"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazel-contrib/buildtools/v10/build"
)

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// isHexEndingInE reports whether tok is a 0x/0X hex literal whose final digit is e or E.
func isHexEndingInE(tok []byte) bool {
	if len(tok) < 3 || tok[0] != '0' || (tok[1] != 'x' && tok[1] != 'X') {
		return false
	}
	last := tok[len(tok)-1]
	if last != 'e' && last != 'E' {
		return false
	}
	for _, b := range tok[2 : len(tok)-1] {
		if !isHexDigit(b) {
			return false
		}
	}
	return true
}

// containsHexSum reports whether src contains a hex literal ending in e/E
// immediately followed by + or - (e.g. 0x1e+5).
func containsHexSum(src []byte) bool {
	for i := 0; i+3 < len(src); i++ {
		if src[i] != '0' || (src[i+1] != 'x' && src[i+1] != 'X') {
			continue
		}
		j := i + 2
		for j < len(src) && isHexDigit(src[j]) {
			j++
		}
		if j > i+2 && j < len(src) && (src[j] == '+' || src[j] == '-') && (src[j-1] == 'e' || src[j-1] == 'E') {
			return true
		}
	}
	return false
}

// parseDefault is build.ParseDefault for a source that can have line continuations
// before "\r\n", and sums such as 0x1e+5.
//
// buildtools takes the "e+" for an exponent and reads 0x1e+5 as one number. It sees
// 0x1f+5 as a sum, so the last digit is changed for the parser and then put back.
func parseDefault(path string, src []byte) (*build.File, error) {
	if !containsHexSum(src) {
		return build.ParseDefault(path, joinContinuations(src))
	}
	code := bytes.Clone(src)
	hidden := make(map[int]string) // the numbers by their offset
	if !hasLoneCR(src) {
		tokens, _ := lexer.Lex(src)
		for _, token := range tokens {
			start, end := token.Span.Start, token.Span.End
			if token.Kind == cstsyntax.KindInteger && end < len(src) && (src[end] == '+' || src[end] == '-') && isHexEndingInE(src[start:end]) {
				hidden[start] = string(src[start:end])
				code[end-1] = 'f'
			}
		}
	}
	f, err := build.ParseDefault(path, joinContinuations(code))
	if err != nil {
		var syntaxErr build.ParseError
		if errors.As(err, &syntaxErr) {
			// Do not show the changed digit to the user.
			for _, number := range hidden {
				if strings.HasSuffix(syntaxErr.Message, " near "+number[:len(number)-1]+"f") {
					syntaxErr.Message = strings.TrimSuffix(syntaxErr.Message, "f") + number[len(number)-1:]
					return nil, syntaxErr
				}
			}
		}
		return nil, err
	}
	var misread *build.LiteralExpr
	build.Walk(f, func(e build.Expr, _ []build.Expr) {
		number, ok := e.(*build.LiteralExpr)
		if !ok {
			return
		}
		if text, ok := hidden[number.Start.Byte]; ok && len(text) == len(number.Token) {
			number.Token = text
			delete(hidden, number.Start.Byte)
		} else if containsHexSum([]byte(number.Token)) {
			misread = number
		}
	})
	if misread != nil {
		return nil, build.ParseError{Message: "add a space after the hex number in " + misread.Token, Filename: path, Pos: misread.Start}
	}
	if len(hidden) > 0 {
		return nil, build.ParseError{Message: "cannot read a hex number that ends in e before + or -", Filename: path, Pos: build.Position{Line: 1, LineRune: 1}}
	}
	return f, nil
}
