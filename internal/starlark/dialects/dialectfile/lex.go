package dialectfile

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokNewline
	tokIndent
	tokDedent
	tokName
	tokNumber
	tokString
	tokOp
)

type token struct {
	kind  tokenKind
	text  string // as written
	value string // the decoded value of a string
	line  int
	col   int // in runes, from 1
}

// describe names a token in an error message.
func (t token) describe() string {
	switch t.kind {
	case tokEOF:
		return "the end of the file"
	case tokNewline:
		return "the end of the line"
	case tokIndent:
		return "an indented line"
	case tokDedent:
		return "the end of the block"
	case tokString:
		return "a string"
	}
	text := t.text
	if len(text) > 40 {
		text = strings.ToValidUTF8(text[:40], "") + "..."
	}
	return fmt.Sprintf("%q", text)
}

// lexer splits the text into tokens, one at a time, so that the header can be
// understood before the rest is looked at.
type lexer struct {
	file      string
	src       string
	pos       int
	line      int
	lineStart int
	counted   int // the position whose column is col
	col       int
	atStart   bool     // before the first token of a line
	indents   []string // the white space of each open block
	pending   int      // dedents to report
	brackets  []byte   // the closing bracket of each open one
	ended     bool     // the last line has its end
}

func newLexer(file, src string) *lexer {
	return &lexer{file: file, src: src, line: 1, col: 1, atStart: true}
}

// here returns the position of pos, which is in the current line. It counts on from
// the last call, or a long line would take quadratic time.
func (l *lexer) here(pos int) token {
	if pos < l.counted {
		l.counted, l.col = l.lineStart, 1
	}
	l.col += utf8.RuneCountInString(l.src[l.counted:pos])
	l.counted = pos
	return token{line: l.line, col: l.col}
}

func (l *lexer) fail(pos int, format string, args ...any) error {
	at := l.here(pos)
	return &Error{File: l.file, Line: at.line, Col: at.col, Msg: fmt.Sprintf(format, args...)}
}

// newline returns the length of the line end at pos, or 0.
func (l *lexer) newline(pos int) int {
	switch {
	case strings.HasPrefix(l.src[pos:], "\r\n"):
		return 2
	case strings.HasPrefix(l.src[pos:], "\n"):
		return 1
	}
	return 0
}

func (l *lexer) startLine(pos int) {
	l.pos, l.lineStart, l.counted, l.col = pos, pos, pos, 1
	l.line++
}

func (l *lexer) next() (token, error) {
	if l.atStart {
		if err := l.indentation(); err != nil {
			return token{}, err
		}
	}
	if l.pending != 0 {
		t := l.here(l.pos)
		if l.pending > 0 {
			t.kind = tokIndent
			l.pending = 0
		} else {
			t.kind = tokDedent
			l.pending++
		}
		return t, nil
	}
	l.skipBlank()
	start := l.pos
	t := l.here(start)
	if start == len(l.src) {
		if len(l.brackets) > 0 {
			return t, l.fail(start, "missing %q before the end of the file", string(l.brackets[len(l.brackets)-1]))
		}
		if !l.ended {
			l.ended, l.atStart = true, true
			t.kind = tokNewline
		}
		return t, nil
	}
	if n := l.newline(start); n > 0 {
		l.startLine(start + n)
		l.atStart = true
		t.kind = tokNewline
		return t, nil
	}
	c, size := utf8.DecodeRuneInString(l.src[start:])
	switch {
	case c == '"' || c == '\'':
		return l.str(t, start, false)
	case c == '_' || unicode.IsLetter(c):
		end := start + size
		for end < len(l.src) {
			c, size := utf8.DecodeRuneInString(l.src[end:])
			if c != '_' && !unicode.IsLetter(c) && !unicode.IsDigit(c) {
				break
			}
			end += size
		}
		t.kind, t.text = tokName, l.src[start:end]
		if end < len(l.src) && (l.src[end] == '"' || l.src[end] == '\'') {
			switch t.text {
			case "r", "b", "rb", "br":
				l.pos = end
				return l.str(t, start, strings.Contains(t.text, "r"))
			}
			return t, l.fail(start, "strings with the prefix %q are not supported", t.text)
		}
		l.pos = end
		return t, nil
	case c >= '0' && c <= '9':
		end := start + 1
		for end < len(l.src) && (l.src[end] == '.' || l.src[end] == '_' || isAlnum(l.src[end])) {
			end++
		}
		l.pos = end
		t.kind, t.text = tokNumber, l.src[start:end]
		return t, nil
	}
	t.kind = tokOp
	for _, op := range []string{"...", "->", "**", "//"} {
		if strings.HasPrefix(l.src[start:], op) {
			t.text = op
			l.pos += len(op)
			return t, nil
		}
	}
	if !strings.ContainsRune("()[]{},:=.*|+-/@", c) {
		return t, l.fail(start, "unexpected character %q", c)
	}
	t.text = string(c)
	l.pos += size
	switch c {
	case '(', '[', '{':
		if len(l.brackets) == maxBrackets {
			return t, l.fail(start, "brackets are nested too deeply (limit %d)", maxBrackets)
		}
		l.brackets = append(l.brackets, map[rune]byte{'(': ')', '[': ']', '{': '}'}[c])
	case ')', ']', '}':
		n := len(l.brackets)
		if n == 0 || l.brackets[n-1] != byte(c) {
			return t, l.fail(start, "unexpected %q", c)
		}
		l.brackets = l.brackets[:n-1]
	}
	return t, nil
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// skipBlank skips spaces and comments, and line ends inside brackets.
func (l *lexer) skipBlank() {
	for l.pos < len(l.src) {
		switch c := l.src[l.pos]; {
		case c == ' ' || c == '\t' || c == '\f':
			l.pos++
		case c == '#':
			end := strings.IndexByte(l.src[l.pos:], '\n')
			if end < 0 {
				l.pos = len(l.src)
				return
			}
			l.pos += end
			if l.src[l.pos-1] == '\r' {
				l.pos--
			}
		case len(l.brackets) > 0 && l.newline(l.pos) > 0:
			l.startLine(l.pos + l.newline(l.pos))
		default:
			return
		}
	}
}

// indentation skips empty lines and compares the white space of the next line with
// that of the open blocks.
func (l *lexer) indentation() error {
	for {
		start := l.pos
		for l.pos < len(l.src) && (l.src[l.pos] == ' ' || l.src[l.pos] == '\t') {
			l.pos++
		}
		space := l.src[start:l.pos]
		l.skipBlank()
		if l.pos == len(l.src) {
			l.atStart, l.ended, l.pending = false, true, -len(l.indents)
			l.indents = nil
			return nil
		}
		if n := l.newline(l.pos); n > 0 {
			l.startLine(l.pos + n)
			continue
		}
		l.atStart = false
		top := ""
		if len(l.indents) > 0 {
			top = l.indents[len(l.indents)-1]
		}
		if space == top {
			return nil
		}
		if strings.HasPrefix(space, top) {
			l.indents = append(l.indents, space)
			l.pending = 1
			return nil
		}
		for len(l.indents) > 0 && l.indents[len(l.indents)-1] != space {
			l.indents = l.indents[:len(l.indents)-1]
			l.pending--
		}
		if len(l.indents) == 0 && space != "" {
			return l.fail(l.pos, "the indentation does not match any line above")
		}
		return nil
	}
}

// str reads the string whose quote is at l.pos. Its token starts at start.
func (l *lexer) str(t token, start int, raw bool) (token, error) {
	quote := l.src[l.pos : l.pos+1]
	if strings.HasPrefix(l.src[l.pos:], strings.Repeat(quote, 3)) {
		quote = strings.Repeat(quote, 3)
	}
	unclosed := func() error {
		return &Error{File: l.file, Line: t.line, Col: t.col, Msg: "the string is not closed"}
	}
	l.pos += len(quote)
	var value strings.Builder
	for l.pos < len(l.src) {
		rest := l.src[l.pos:]
		switch {
		case strings.HasPrefix(rest, quote):
			l.pos += len(quote)
			t.kind, t.text, t.value = tokString, l.src[start:l.pos], value.String()
			return t, nil
		case l.newline(l.pos) > 0:
			if len(quote) == 1 {
				return t, unclosed()
			}
			value.WriteByte('\n')
			l.startLine(l.pos + l.newline(l.pos))
		case rest[0] == '\\' && len(rest) > 1:
			if n := l.newline(l.pos + 1); n > 0 {
				if raw {
					value.WriteString("\\\n")
				}
				l.startLine(l.pos + 1 + n)
				continue
			}
			known := map[byte]string{'n': "\n", 't': "\t", '\\': `\`, '\'': "'", '"': `"`}[rest[1]]
			if raw || known == "" {
				known = rest[:2]
				if rest[1] >= utf8.RuneSelf {
					known = rest[:1]
				}
			}
			value.WriteString(known)
			if rest[1] >= utf8.RuneSelf {
				l.pos++
			} else {
				l.pos += 2
			}
		default:
			value.WriteByte(rest[0])
			l.pos++
		}
	}
	return t, unclosed()
}
