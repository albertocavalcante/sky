package lsp

import (
	"bytes"

	"go.starlark.net/syntax"
)

// Tab-indented Starlark.
//
// Starlark allows tabs for indentation (go.starlark.net advances a tab to the
// next multiple of 8 relative to the character's index in the line), but the buildtools parser behind most
// language features does not count a tab at all: in `def f(a):\n\treturn a` the
// body is indented by zero columns and the parse fails.
//
// parseableSource gives the buildtools parser a shadow copy of the buffer in
// which only the indentation of each logical line is rewritten. The rewrite
// keeps every line's byte length and the number of characters in its leading
// whitespace, so every byte offset, line number and UTF-16 column in the shadow
// is the same as in the document: syntax trees from the shadow can be used with
// the original text unchanged, and nothing has to be mapped back.
//
// buildtools counts only spaces in leading whitespace, ignoring tabs. A line
// of leading whitespace of length n becomes r spaces followed by n-r tabs,
// where r is the line's nesting depth (0 for no indentation, 1 for the first
// level, and so on). Each level needs at least one character, so r <= n holds
// unless one block of lines mixes styles, for example four spaces for one
// level and a single tab, which Starlark counts as eight columns, for the
// next: the tab cannot become two spaces without changing the line length. Such files are reported with a
// diagnostic instead of being silently dropped.

// indentLine is the leading whitespace of a logical line that carries code.
type indentLine struct {
	line       int // 0-based line number
	start, end int // byte range of the leading whitespace
	width      int // Starlark indentation width (tabs advance to a multiple of 8)
	hasTab     bool
}

// tabColumns advances an indentation width over one tab at character index
// idx of the line, exactly as the go.starlark.net scanner does: by 8-(idx%8)
// columns, so "\t\t" is 15 columns wide, not 16.
func tabColumns(width, idx int) int { return width + 8 - idx%8 }

// indentAnalysis is the result of analysing a buffer's indentation.
type indentAnalysis struct {
	// Source is what to hand to the buildtools parser: the input itself unless
	// the file is tab-indented and can be rewritten.
	Source []byte
	// HasTabs reports that some line is indented with a tab.
	HasTabs bool
	// Unsupported reports that the indentation mixes tabs and spaces in a way
	// that cannot be rewritten (see above); Line and EndCol locate the first
	// line that cannot be represented.
	Unsupported bool
	Line        int // 0-based
	EndCol      int // length in characters of that line's leading whitespace
	// Rejected reports that go.starlark.net itself rejects the file (RejectErr
	// says why). Source is then the input and no feature may treat the file
	// as valid.
	Rejected  bool
	RejectErr error
	// TabLine and TabEndCol locate the first line indented with a tab.
	TabLine, TabEndCol int
}

// analyzeIndentation inspects the indentation of src. Files without a tab in
// their indentation are returned as is.
func analyzeIndentation(src []byte) indentAnalysis {
	res := indentAnalysis{Source: src}
	if bytes.IndexByte(src, '\t') < 0 {
		return res
	}
	lines := indentLines(src)
	for _, l := range lines {
		if l.hasTab {
			res.HasTabs = true
			res.TabLine, res.TabEndCol = l.line, l.end-l.start
			break
		}
	}
	if !res.HasTabs {
		return res // tabs only inside brackets, strings or comments
	}
	// Starlark accepts tab indentation but not every use of it. Only rewrite
	// what Starlark accepts, so features never run on a rejected file.
	if _, err := syntax.Parse("", src, 0); err != nil {
		res.Rejected, res.RejectErr = true, err
		return res
	}

	// A line's rank is its depth in the indentation stack, as the Starlark
	// scanner computes it: deeper than the line above pushes a level, a
	// shallower one pops back to the level of equal width.
	ranks := make([]int, len(lines))
	stack := []int{0}
	for i, l := range lines {
		for len(stack) > 1 && stack[len(stack)-1] > l.width {
			stack = stack[:len(stack)-1]
		}
		if stack[len(stack)-1] < l.width {
			stack = append(stack, l.width)
		}
		// A dedent between two levels is a Starlark error, caught above.
		ranks[i] = len(stack) - 1
		if ranks[i] > l.end-l.start && !res.Unsupported {
			// The first such line in file order.
			res.Unsupported = true
			res.Line = l.line
			res.EndCol = l.end - l.start
		}
	}
	if res.Unsupported {
		return res
	}

	shadow := make([]byte, len(src))
	copy(shadow, src)
	for k, l := range lines {
		r := ranks[k]
		for i := l.start; i < l.end; i++ {
			if i-l.start < r {
				shadow[i] = ' '
			} else {
				shadow[i] = '\t'
			}
		}
	}
	res.Source = shadow
	return res
}

// parseableSource returns src with tab indentation rewritten so that the
// buildtools parser sees the nesting Starlark sees. See the comment above.
func parseableSource(src []byte) []byte {
	return analyzeIndentation(src).Source
}

// indentLines returns the leading whitespace of every logical line of src that
// contains code. Lines that continue inside brackets, inside a triple-quoted
// string or after a backslash, blank lines and comment-only lines do not take
// part in indentation.
func indentLines(src []byte) []indentLine {
	var lines []indentLine
	n := len(src)
	depth, lineNo := 0, 0
	atStart := true
	for i := 0; i < n; {
		if atStart {
			atStart = false
			l := indentLine{line: lineNo, start: i}
			j := i
			for j < n && (src[j] == ' ' || src[j] == '\t') {
				if src[j] == '\t' {
					l.hasTab = true
					l.width = tabColumns(l.width, j-i)
				} else {
					l.width++
				}
				j++
			}
			if j < n && src[j] != '\n' && src[j] != '\r' && src[j] != '#' {
				l.end = j
				lines = append(lines, l)
			}
			i = j
			continue
		}
		switch c := src[i]; c {
		case '\n':
			lineNo++
			i++
			atStart = depth == 0
		case '\\':
			// A backslash before the line break joins the next line.
			switch {
			case i+1 < n && src[i+1] == '\n':
				lineNo++
				i += 2
			case i+2 < n && src[i+1] == '\r' && src[i+2] == '\n':
				lineNo++
				i += 3
			default:
				i++
			}
		case '#':
			for i < n && src[i] != '\n' {
				i++
			}
		case '"', '\'':
			var newlines int
			i, newlines = skipString(src, i)
			lineNo += newlines
		case '(', '[', '{':
			depth++
			i++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
			i++
		default:
			i++
		}
	}
	return lines
}

// skipString returns the offset just past the string literal that opens at
// src[i] and the number of line breaks inside it. An unterminated
// single-quoted string ends at the line break; it is not consumed.
func skipString(src []byte, i int) (end, newlines int) {
	q := src[i]
	triple := i+2 < len(src) && src[i+1] == q && src[i+2] == q
	if triple {
		i += 3
	} else {
		i++
	}
	for i < len(src) {
		switch c := src[i]; {
		case c == '\\' && i+1 < len(src):
			if src[i+1] == '\n' {
				newlines++
			}
			i += 2
		case c == '\n':
			if !triple {
				return i, newlines
			}
			newlines++
			i++
		case c == q && !triple:
			return i + 1, newlines
		case c == q && i+2 < len(src) && src[i+1] == q && src[i+2] == q:
			return i + 3, newlines
		default:
			i++
		}
	}
	return len(src), newlines
}
