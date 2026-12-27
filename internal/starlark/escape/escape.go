// Package escape helps to parse files whose host accepts more escapes in string
// literals than go.starlark.net.
//
// Buck2 keeps the backslash of an unknown escape such as "\d", and accepts "\x80"
// to "\xff" and "\200" to "\377" in strings, not only in bytes: see escape and
// escape_bytes in starlark-rust/starlark_syntax/src/lexer.rs of facebook/buck2 at
// 588f3e828a606321a670492562b4f4c7697f2201.
//
// Bazel accepts non-ASCII octal escapes "\200" to "\377" in string literals when
// stringLiteralsAreAsciiOnly is false (all Bazel file kinds except .scl): see
// escapedStringLiteral in src/main/java/net/starlark/java/syntax/Lexer.java and
// BzlCompileFunction.java of bazelbuild/bazel at 9.4.0.
package escape

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
)

// Rules selects which host's extra string escapes [Mask] hides from go.starlark.net.
type Rules int

const (
	// Buck2 accepts unknown escapes such as "\d", "\x80" to "\xff", and "\200"
	// to "\377" in strings, and unknown escapes in bytes.
	Buck2 Rules = iota
	// Bazel accepts non-ASCII octal escapes "\200" to "\377" in strings.
	Bazel
)

// Mask returns src with a mark for the backslash of each escape that the host
// selected by rules accepts beyond go.starlark.net, so that go.starlark.net can
// parse it. Positions stay the same, but the values of these strings do not.
// Without such an escape it returns src itself. Unmask needs the mark, a control
// character that src does not have.
func Mask(src []byte, rules Rules) (masked []byte, mark byte) {
	if !bytes.Contains(src, []byte(`\`)) {
		return src, 0
	}
	mark = unusedMark(src)
	tokens, _ := lexer.Lex(src)
	out := src
	for _, token := range tokens {
		if token.Kind != syntax.KindString && token.Kind != syntax.KindBytes {
			continue
		}
		text := string(src[token.Span.Start:token.Span.End])
		quote := strings.IndexAny(text, `"'`)
		if quote < 0 || strings.ContainsAny(text[:quote], "rR") {
			continue
		}
		for i := quote; i+1 < len(text); i++ {
			if text[i] != '\\' {
				continue
			}
			if maskEscape(text[i+1:], token.Kind == syntax.KindBytes, rules) {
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
// escape. If it has all of them, the mark is the last one.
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
	return strings.NewReplacer(`\\`, `\\`, string(rune(mark)), `\`, quoted, `\`).Replace(message)
}

// maskEscape reports whether the host selected by rules accepts an escape that
// go.starlark.net rejects. s starts behind its backslash and is not empty.
func maskEscape(s string, isBytes bool, rules Rules) bool {
	switch rules {
	case Bazel:
		return !isBytes && isNonASCIIOctal(s)
	case Buck2:
		return onlyBuck2(s, isBytes)
	default:
		return false
	}
}

// isNonASCIIOctal reports whether s begins with a valid octal escape in \200-\377.
func isNonASCIIOctal(s string) bool {
	digits := ""
	for len(digits) < 3 && len(digits) < len(s) && '0' <= s[len(digits)] && s[len(digits)] <= '7' {
		digits = s[:len(digits)+1]
	}
	if digits == "" {
		return false
	}
	n, err := strconv.ParseUint(digits, 8, 8)
	return err == nil && n >= 0x80
}

// onlyBuck2 reports whether only Buck2 accepts an escape. s starts behind its
// backslash and is not empty.
func onlyBuck2(s string, isBytes bool) bool {
	switch c := s[0]; {
	case strings.IndexByte("abfnrtvuU\\'\"\r\n", c) >= 0:
		return false // The same in both, or an error in both.
	case c == 'x':
		n, err := strconv.ParseUint(s[1:min(3, len(s))], 16, 8)
		return err == nil && n >= 0x80 && !isBytes
	case '0' <= c && c <= '7':
		return !isBytes && isNonASCIIOctal(s)
	default:
		return true
	}
}
