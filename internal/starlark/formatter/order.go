package formatter

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazelbuild/buildtools/build"
)

// verifyOrder checks that out has the code of src in the same order. It is for
// files in which only the layout may change.
func verifyOrder(src, out []byte, path string) error {
	if slices.Equal(codeInOrder(src), codeInOrder(out)) {
		return nil
	}
	return fmt.Errorf("%w: %s: formatting changes the code or its order", ErrInvalidFormattedOutput, path)
}

// codeInOrder returns the tokens of src without the layout. Strings and numbers
// are normalized, because the formatter changes how they are written. So is an
// if that is alone in an else, which the printer writes as elif. Commas and
// semicolons are left out, and so are parentheses with something in them: the
// printer writes not not a as not (not a).
func codeInOrder(src []byte) []string {
	tokens, _ := lexer.Lex(src)
	code := make([]string, 0, len(tokens))
	docstring := false // the next string, if any, is the first in a block
	inDef, wasOpen, depth := false, false, 0
	for _, token := range tokens {
		text := token.Text
		switch token.Kind {
		case syntax.KindIndent:
			docstring = true
			continue
		case syntax.KindString:
			if value, _, err := build.Unquote(text); err == nil {
				if docstring {
					value = strings.Join(strings.Fields(value), " ")
				}
				text = strconv.Quote(value)
			}
		case syntax.KindInteger:
			if len(text) > 1 && text[0] == '0' && '0' <= text[1] && text[1] <= '9' {
				text = "0o" + text[1:]
			}
		case syntax.KindFloat:
			if value, err := strconv.ParseFloat(text, 64); err == nil {
				text = strconv.FormatFloat(value, 'g', -1, 64)
			}
		}
		if text == "" || text == "," || text == ";" || token.Kind == syntax.KindNewline {
			continue
		}
		switch text {
		case "def":
			inDef = true
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		case "elif":
			code = append(code, "else", ":")
			text = "if"
		case "if":
			if len(code) > 0 && code[len(code)-1] == "else" { // buildtools accepts else if
				code = append(code, ":")
			}
		}
		docstring = inDef && depth == 0 && text == ":" // def f(): "Doc."
		inDef = inDef && !docstring
		open := text == "("
		if !open && !(text == ")" && !wasOpen) {
			code = append(code, text)
		}
		wasOpen = open
	}
	return code
}
