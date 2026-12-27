package escape_test

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/escape"
)

func TestMask(t *testing.T) {
	for src, want := range map[string]string{
		`"\d"`:                     `"?d"`,
		`'''\d\\d'''`:              `'''?d\\d'''`,
		`b"\d\x85\377"`:            `b"?d\x85\377"`,
		`r"\d" + rb'\x85'`:         `r"\d" + rb'\x85'`,
		`"\x7f\x80\xff\x8\xg0"`:    `"\x7f?x80?xff\x8\xg0"`,
		`"\177\200\377\400\8\0"`:   `"\177?200?377\400?8\0"`,
		`"\1a\47\1778\2008"`:       `"\1a\47\1778?2008"`,
		`"\u0041\ud800\U1"`:        `"\u0041\ud800\U1"`,
		`R"\d" + bR'\x85'`:         `R"\d" + bR'\x85'`,
		`"\N{x}\é\ "`:              `"?N{x}?é? "`,
		`"\a\b\f\n\r\t\v\\\'\""`:   `"\a\b\f\n\r\t\v\\\'\""`,
		"\"a\\\nb\\\r\nc\"":        "\"a\\\nb\\\r\nc\"",
		`x = 1 # "\d"`:             `x = 1 # "\d"`,
		"x = \\\n    \"\\d\"\n":    "x = \\\n    \"?d\"\n",
		`"\d" + f(a = "\w", *b)`:   `"?d" + f(a = "?w", *b)`,
		"\"\"\"\\d\n\\x85\"\"\"\n": "\"\"\"?d\n?x85\"\"\"\n",
		`"\d`:                      `"?d`,
		``:                         ``,
	} {
		masked, mark := escape.Mask([]byte(src), escape.Buck2)
		want = strings.ReplaceAll(want, "?", string(rune(mark)))
		if got := string(masked); got != want {
			t.Errorf("%s: got %s, want %s", src, got, want)
		}
	}
}

func TestMaskBazel(t *testing.T) {
	for src, want := range map[string]string{
		`"\200"`:                   `"?200"`,
		`"\377"`:                   `"?377"`,
		`"\177\200\377\400\8\0"`:   `"\177?200?377\400\8\0"`,
		`"\1a\47\1778\2008"`:       `"\1a\47\1778?2008"`,
		`"\\200\\\200"`:            `"\\200\\?200"`,
		`"\d"`:                     `"\d"`,
		`"\x7f\x80\xff\x8\xg0"`:    `"\x7f\x80\xff\x8\xg0"`,
		`"\u0041\ud800\U1"`:        `"\u0041\ud800\U1"`,
		`"\N{x}\é\ "`:              `"\N{x}\é\ "`,
		`b"\d\x85\200\377"`:        `b"\d\x85\200\377"`,
		`r"\200" + R'\377'`:        `r"\200" + R'\377'`,
		`'''\200\\200'''`:          `'''?200\\200'''`,
		"\"\"\"\\200\n\\377\"\"\"": "\"\"\"?200\n?377\"\"\"",
		`x = 1 # "\200"`:           `x = 1 # "\200"`,
		"x = \\\n    \"\\200\"\n":  "x = \\\n    \"?200\"\n",
		`"\200`:                    `"?200`,
		``:                         ``,
	} {
		masked, mark := escape.Mask([]byte(src), escape.Bazel)
		want = strings.ReplaceAll(want, "?", string(rune(mark)))
		if got := string(masked); got != want {
			t.Errorf("%s: got %s, want %s", src, got, want)
		}
	}
}

func TestMaskKeepsTheSource(t *testing.T) {
	for _, tc := range []struct {
		src   string
		rules escape.Rules
	}{
		{`"\d"`, escape.Buck2},
		{`"\200"`, escape.Bazel},
	} {
		src := []byte(tc.src)
		escape.Mask(src, tc.rules)
		if string(src) != tc.src {
			t.Errorf("Mask(%v) changed its argument to %s", tc.rules, src)
		}
	}
}

// buck2 is escape and escape_bytes of starlark-rust. It reports whether they accept
// the content of a string.
func buck2(content string) bool {
	runes := []rune(content)
	next := 0
	number := func(least, most, base int) (uint64, bool) {
		digits := ""
		for len(digits) < most && next < len(runes) && runes[next] < 0x80 {
			if _, err := strconv.ParseUint(string(runes[next]), base, 8); err != nil {
				break
			}
			digits += string(runes[next])
			next++
		}
		n, _ := strconv.ParseUint(digits, base, 64)
		return n, len(digits) >= least && n <= utf8.MaxRune && utf8.ValidRune(rune(n))
	}
	for next < len(runes) {
		next++
		if runes[next-1] != '\\' {
			continue
		}
		if next == len(runes) {
			return false
		}
		next++
		ok := true
		switch c := runes[next-1]; {
		case c == 'x':
			_, ok = number(2, 2, 16)
		case c == 'u':
			_, ok = number(4, 4, 16)
		case c == 'U':
			_, ok = number(8, 8, 16)
		case '0' <= c && c <= '7':
			next--
			var n uint64
			n, ok = number(1, 3, 8)
			ok = ok && n <= 255
		}
		if !ok {
			return false
		}
	}
	return true
}

// bazelPlusStarlark reports whether go.starlark.net accepts content once Bazel's
// extra non-ASCII octal escapes (\200-\377) are allowed in strings.
func bazelPlusStarlark(content string, isBytes bool) bool {
	runes := []rune(content)
	next := 0
	number := func(least, most, base int) (uint64, bool) {
		digits := ""
		for len(digits) < most && next < len(runes) && runes[next] < 0x80 {
			if _, err := strconv.ParseUint(string(runes[next]), base, 8); err != nil {
				break
			}
			digits += string(runes[next])
			next++
		}
		n, _ := strconv.ParseUint(digits, base, 64)
		return n, len(digits) >= least && n <= utf8.MaxRune && utf8.ValidRune(rune(n))
	}
	for next < len(runes) {
		next++
		if runes[next-1] != '\\' {
			continue
		}
		if next == len(runes) {
			return false
		}
		next++
		var ok bool
		switch c := runes[next-1]; {
		case strings.IndexRune("abfnrtv\\'\"\n", c) >= 0:
			ok = true
		case c == 'x':
			var n uint64
			n, ok = number(2, 2, 16)
			ok = ok && (isBytes || n < 0x80)
		case c == 'u':
			_, ok = number(4, 4, 16)
		case c == 'U':
			_, ok = number(8, 8, 16)
		case '0' <= c && c <= '7':
			next--
			var n uint64
			n, ok = number(1, 3, 8)
			ok = ok && n <= 255
		default:
			ok = false
		}
		if !ok {
			return false
		}
	}
	return true
}

// After Mask, go.starlark.net accepts what Buck2 accepts, and nothing else.
func TestMaskRandomStrings(t *testing.T) {
	parts := []string{"\\", "x", "u", "U", "N", "0", "1", "2", "3", "4", "7", "8", "9", "a", "d", "f", "é", "D800", "00", "000", "0010ffff", "85", " ", "\\n", "\\\\"}
	accepted, refused := 0, 0
	for seed := range uint64(30000) {
		r := rand.New(rand.NewPCG(seed, 1))
		var content strings.Builder
		for range 1 + r.IntN(7) {
			if r.IntN(2) == 0 {
				content.WriteString("\\")
			}
			content.WriteString(parts[r.IntN(len(parts))])
		}
		text := content.String()
		if (len(text)-len(strings.TrimRight(text, "\\")))%2 == 1 {
			text += "d" // a backslash would escape the closing quote
		}
		quote := []string{`"`, `'`, `"""`, `'''`}[r.IntN(4)]
		src := []string{"", "b"}[r.IntN(2)] + quote + text + quote
		out, _ := escape.Mask([]byte(src), escape.Buck2)
		masked := string(out)
		if len(masked) != len(src) || utf8.RuneCountInString(masked) != utf8.RuneCountInString(src) {
			t.Fatalf("%s became %s", src, masked)
		}
		_, err := (&syntax.FileOptions{}).ParseExpr("", masked, 0)
		if want := buck2(text); (err == nil) != want {
			t.Fatalf("%s became %s: got %v, Buck2 accepts it: %t", src, masked, err, want)
		}
		if _, err := (&syntax.FileOptions{}).ParseExpr("", src, 0); err == nil && masked != src {
			t.Fatalf("%s needs no change, but became %s", src, masked)
		}
		if err == nil {
			accepted++
		} else {
			refused++
		}
	}
	if accepted < 5000 || refused < 5000 {
		t.Errorf("accepted %d, refused %d: the strings do not vary enough", accepted, refused)
	}
}

// After Mask with escape.Bazel, go.starlark.net accepts \200-\377 in strings in
// addition to standard escapes, and nothing else.
func TestMaskBazelRandomStrings(t *testing.T) {
	parts := []string{"\\", "x", "u", "U", "N", "0", "1", "2", "3", "4", "7", "8", "9", "a", "d", "f", "é", "D800", "00", "000", "200", "377", "400", "85", " ", "\\n", "\\\\"}
	accepted, refused := 0, 0
	for seed := range uint64(30000) {
		r := rand.New(rand.NewPCG(seed, 2))
		var content strings.Builder
		for range 1 + r.IntN(7) {
			if r.IntN(2) == 0 {
				content.WriteString("\\")
			}
			content.WriteString(parts[r.IntN(len(parts))])
		}
		text := content.String()
		if (len(text)-len(strings.TrimRight(text, "\\")))%2 == 1 {
			text += "a" // a backslash would escape the closing quote
		}
		quote := []string{`"`, `'`, `"""`, `'''`}[r.IntN(4)]
		isBytes := r.IntN(2) == 1
		prefix := ""
		if isBytes {
			prefix = "b"
		}
		src := prefix + quote + text + quote
		out, _ := escape.Mask([]byte(src), escape.Bazel)
		masked := string(out)
		if len(masked) != len(src) || utf8.RuneCountInString(masked) != utf8.RuneCountInString(src) {
			t.Fatalf("%s became %s", src, masked)
		}
		_, err := (&syntax.FileOptions{}).ParseExpr("", masked, 0)
		if want := bazelPlusStarlark(text, isBytes); (err == nil) != want {
			t.Fatalf("%s became %s: got %v, want accepted=%t", src, masked, err, want)
		}
		if _, err := (&syntax.FileOptions{}).ParseExpr("", src, 0); err == nil && masked != src {
			t.Fatalf("%s needs no change, but became %s", src, masked)
		}
		if err == nil {
			accepted++
		} else {
			refused++
		}
	}
	if accepted < 3000 || refused < 5000 {
		t.Errorf("accepted %d, refused %d: the strings do not vary enough", accepted, refused)
	}
}
