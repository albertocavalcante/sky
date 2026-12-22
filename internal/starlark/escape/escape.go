// Package escape helps to parse files whose host accepts more escapes in string
// literals than go.starlark.net.
//
// Buck2 keeps the backslash of an unknown escape such as "\d", and accepts "\x80"
// to "\xff" and "\200" to "\377" in strings, not only in bytes: see escape and
// escape_bytes in starlark-rust/starlark_syntax/src/lexer.rs of facebook/buck2 at
// 588f3e828a606321a670492562b4f4c7697f2201.
package escape

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
)

// Mask returns src with a mark for the backslash of each escape that only Buck2
// accepts, so that go.starlark.net can parse it. Positions stay the same, but the
// values of these strings do not. Without such an escape it returns src itself.
// Unmask needs the mark, a control character that src does not have.
func Mask(src []byte) (masked []byte, mark byte) {
	if !bytes.Contains(src, []byte(`\`)) {
		return src, 0
	}
	mark = unusedMark(src)
	tokens, _ := lexer.Lex(src)
	out := src
	for _, token := range tokens {
		// go.starlark.net rejects an f-string, but reads the string after its prefix
		// first. For the error about the f-string, that string has to be valid. A
		// raw one counts too, as the prefix "fr" is a name to go.starlark.net.
		isFString := token.Kind == syntax.KindFString
		if token.Kind != syntax.KindString && token.Kind != syntax.KindBytes && !isFString {
			continue
		}
		text := string(src[token.Span.Start:token.Span.End])
		quote := strings.IndexAny(text, `"'`)
		if quote < 0 || !isFString && strings.ContainsAny(text[:quote], "rR") {
			continue
		}
		for i := quote; i+1 < len(text); i++ {
			if text[i] != '\\' {
				continue
			}
			if onlyBuck2(text[i+1:], token.Kind == syntax.KindBytes) {
				if &out[0] == &src[0] {
					out = bytes.Clone(src)
				}
				out[int(token.Span.Start)+i] = mark
			}
			i++ // The next character is no backslash of its own.
		}
	}
	return out, mark
}

// unusedMark returns a control character that src has neither as it is nor as an
// escape.
func unusedMark(src []byte) byte {
	lower := bytes.ToLower(src)
	var mark byte
	for mark = 0x0e; mark < 0x1f; mark++ {
		used := bytes.IndexByte(src, mark) >= 0
		for _, form := range []string{`\x%02x`, `\%o`, `\0%o`, `\u%04x`, `\u%08x`} {
			used = used || bytes.Contains(lower, fmt.Appendf(nil, form, mark))
		}
		if !used {
			break
		}
	}
	return mark
}

// Unmask returns a message about a masked file with the backslashes of the source.
func Unmask(message string, mark byte) string {
	quoted := fmt.Sprintf(`\x%02x`, mark) // from %q
	return strings.NewReplacer(string(rune(mark)), `\`, quoted, `\`).Replace(message)
}

// onlyBuck2 reports whether only Buck2 accepts an escape. s starts behind its
// backslash and is not empty.
func onlyBuck2(s string, isBytes bool) bool {
	digits, base := "", 16
	switch c := s[0]; {
	case strings.IndexByte("abfnrtvuU\\'\"\r\n", c) >= 0:
		return false // The same in both, or an error in both.
	case c == 'x':
		digits = s[1:min(3, len(s))]
	case '0' <= c && c <= '7':
		base = 8
		for len(digits) < 3 && len(digits) < len(s) && '0' <= s[len(digits)] && s[len(digits)] <= '7' {
			digits = s[:len(digits)+1]
		}
	default:
		return true
	}
	n, err := strconv.ParseUint(digits, base, 8)
	return err == nil && n >= 0x80 && !isBytes
}
