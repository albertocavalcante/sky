package docgen

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/albertocavalcante/sky/internal/mdfence"
)

// escapeInline makes docstring text safe to embed in Markdown. Inline code spans are
// kept; outside them "<" and "&" are escaped (a docstring mentioning List<T> or <name>
// would otherwise be read as HTML and vanish), and a backtick run that never closes is
// written as references so it cannot swallow the text that follows. With cell set the
// result is also safe inside a table cell: "|" is escaped (also inside code spans, where
// GFM still splits cells) and line breaks become spaces.
//
// Renderers do not agree on where a code span begins, for example behind a URL. So no
// "<" of s is in the result, and no character reference: what has one in a code span
// goes through code, which writes it as text.
func escapeInline(s string, cell bool, code func(span, content string) string) string {
	var b strings.Builder
	b.Grow(len(s))
	var seenUnclosed bool
	var lastBacktickRun map[int]int
	trailingBackslashes := 0
	for i := 0; i < len(s); {
		switch c := s[i]; c {
		case '`':
			n := backtickRun(s[i:])
			end := -1
			if seenUnclosed {
				if lastBacktickRun == nil {
					lastBacktickRun = indexLastBacktickRuns(s, i+n)
				}
				if last, ok := lastBacktickRun[n]; ok && last >= i+n {
					end = closingRun(s[i+n:], n)
				}
			} else {
				end = closingRun(s[i+n:], n)
				if end < 0 {
					seenUnclosed = true
				}
			}
			if end < 0 {
				for range n {
					b.WriteString("&#96;")
				}
				trailingBackslashes = 0
				i += n
				continue
			}
			span, content := s[i:i+n+end+n], s[i+n:i+n+end]
			i += len(span)
			if markup().MatchString(content) {
				span = code(span, content)
			}
			if cell {
				span = cellText(span)
			}
			b.WriteString(span)
			trailingBackslashes = updateTrailingBackslashes(trailingBackslashes, span)
		case '\\':
			// What a backslash escapes is literal text in CommonMark, but behind a
			// URL the backslash is a part of that, so it is written as a reference.
			if i+1 < len(s) && strings.IndexByte("<`&", s[i+1]) >= 0 {
				b.WriteString(codeText(s[i+1 : i+2]))
				trailingBackslashes = 0
				i += 2
			} else if i+1 < len(s) && s[i+1] == '\\' {
				b.WriteString(`\\`)
				trailingBackslashes += 2
				i += 2
			} else {
				b.WriteByte(c)
				trailingBackslashes++
				i++
			}
		case '<':
			// GitHub and editors make a link of an address without the brackets too.
			if link := autolink().FindString(s[i:]); link != "" {
				escaped := escapeInline(link[1:len(link)-1], cell, code)
				b.WriteString(escaped)
				trailingBackslashes = updateTrailingBackslashes(trailingBackslashes, escaped)
				i += len(link)
			} else {
				b.WriteString("&lt;")
				trailingBackslashes = 0
				i++
			}
		case '&':
			if characterRef().MatchString(s[i:]) {
				b.WriteString("&amp;")
			} else {
				b.WriteByte('&')
			}
			trailingBackslashes = 0
			i++
		case '|', '\n', '\r':
			switch {
			case c == '|' && cell:
				// A backslash before the pipe would pair with the escape
				// we add, so double the backslashes that precede it.
				for range trailingBackslashes {
					b.WriteByte('\\')
				}
				b.WriteString(`\|`)
			case cell:
				b.WriteByte(' ')
			default:
				b.WriteByte(c)
			}
			trailingBackslashes = 0
			i++
			if c == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
		default:
			b.WriteByte(c)
			trailingBackslashes = 0
			i++
		}
	}
	return defuseLinks(b.String())
}

// updateTrailingBackslashes returns the number of consecutive trailing backslashes
// after appending written to a buffer that previously ended with prev backslashes.
func updateTrailingBackslashes(prev int, written string) int {
	if len(written) == 0 {
		return prev
	}
	if written[len(written)-1] != '\\' {
		return 0
	}
	n := 0
	for n < len(written) && written[len(written)-1-n] == '\\' {
		n++
	}
	if n == len(written) {
		return prev + n
	}
	return n
}

// spanText keeps what a link definition or a table around a code span is made of. Without
// a "]" or "|" in the span, other text could become one.
var spanText = strings.NewReplacer("&#91;", "[", "&#93;", "]", "&#124;", "|", "(", "&#40;")

// flattenNewlines collapses line breaks into single spaces for inline and table-cell text.
var flattenNewlines = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// htmlCode writes a code span for the page.
func htmlCode(_, content string) string {
	content = flattenNewlines.Replace(content)
	if strings.HasPrefix(content, " ") && strings.HasSuffix(content, " ") {
		content = content[1 : len(content)-1]
	}
	return "<code>" + spanText.Replace(codeText(content)) + "</code>"
}

// plainCode writes a code span for the hover text of an editor, as text with its
// backticks. VS Code drops HTML tags there, and other editors show them.
func plainCode(span, _ string) string { return spanText.Replace(codeText(span)) }

// cellText escapes pipes and flattens line breaks for a table cell.
func cellText(s string) string {
	s = flattenNewlines.Replace(s)
	return strings.ReplaceAll(s, "|", `\|`)
}

// escapeBlock escapes multi-line docstring prose with escapeInline, for the page.
func escapeBlock(s string) string {
	text, _ := escapeLines(s, htmlCode)
	return text
}

// escapeLines escapes paragraphs as units so a code span may wrap lines. Fenced code
// blocks keep their text. A line indented 4+ columns is an indented code block
// only when it does not continue a paragraph or a list item (that is, after a blank
// line outside any list); otherwise CommonMark treats it as paragraph text, which must
// be escaped like any other. Indented code with HTML becomes a fenced block, because
// some renderers read indented lines as the text of a footnote. A fence ends that.
//
// Where it is not certain that a line is code, it is escaped: that is only ugly,
// while a live tag is not. So a list, once begun, ends only with a line that is
// not indented and comes after a blank line or opens a fence.
//
// The result has no other fences than those of code, whose lines are fenced.
func escapeLines(s string, code func(span, content string) string) (text string, fenced []string) {
	s = strings.ReplaceAll(s, "\r", "\n") // Markdown ends a line there too
	var out, para, codeLines []string
	fence, opening := "", "" // the open fence, and its line
	writeCode := func() {
		// Some renderers take a line like "```~" for the end, so none in the code is
		// as long as the fence.
		marker, lines := fence[:1], strings.Join(codeLines, "\n")
		if strings.Contains(lines, fence) {
			long := strings.ReplaceAll(mdfence.Fence(strings.ReplaceAll(lines, marker, "`")), "`", marker)
			opening = strings.Replace(opening, fence, long, 1)
			fence = long
		}
		// Escape `<` in the fence info string so table-aware renderers such as
		// markdown-it-py cannot read a line like `~~~ <img src=x>|b` as a table
		// header and emit live HTML.
		opening = strings.ReplaceAll(opening, "<", "&lt;")
		out = append(append(append(out, opening), codeLines...), fence)
		fenced = append(fenced, codeLines...)
		fence, codeLines = "", nil
	}
	flush := func() {
		if len(para) > 0 {
			for line := range strings.SplitSeq(escapeInline(strings.Join(para, "\n"), false, code), "\n") {
				// Escaping can make a fence: "``` a ``" is none until its last backticks,
				// which close nothing, are references. In a list, a fence is text.
				text := strings.TrimLeft(line, " \t")
				if run := fenceOpen(text); run != "" {
					line = line[:len(line)-len(text)] + codeText(run) + text[len(run):]
				}
				out = append(out, line)
			}
			para = nil
		}
		end := len(codeLines) // of indented code, without the blank lines behind it
		for end > 0 && isBlank(codeLines[end-1]) {
			end--
		}
		blanks := codeLines[end:]
		codeLines = codeLines[:end]
		if markup().MatchString(strings.Join(codeLines, "\n")) {
			for i, line := range codeLines {
				codeLines[i] = strings.TrimPrefix(spaceIndent(line), "    ")
			}
			fence, opening = "```", "```"
			writeCode()
		}
		out = append(append(out, codeLines...), blanks...)
		codeLines = nil
	}
	prevBlank := true // start of input counts as a blank line
	inList := false
	for _, line := range strings.Split(s, "\n") {
		blank := isBlank(line)
		indented := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
		opens := fenceOpen(line)
		if fence == "" {
			if listItem().MatchString(line) {
				flush()
				inList = true
			} else if inList && (prevBlank || opens != "") && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !blank {
				inList = false
			}
		}
		closed := false
		switch {
		case fence != "":
			if closed = fenceClose(line, fence); closed {
				writeCode()
			} else {
				codeLines = append(codeLines, line)
			}
		case opens != "" && !inList: // where indentation would change the end of the fence
			flush()
			if len(out) > 0 && bareLinkDef().MatchString(out[len(out)-1]) {
				// Prevent renderers such as marked from absorbing an opening
				// fence as the destination of a preceding link definition (e.g. `[^1]:`).
				last := out[len(out)-1]
				if idx := strings.LastIndex(last, "]:"); idx >= 0 {
					out[len(out)-1] = last[:idx] + "]&#58;" + last[idx+2:]
				}
			}
			fence, opening = opens, line
		case blank && len(codeLines) > 0:
			codeLines = append(codeLines, line)
		case blank:
			flush()
			out = append(out, line)
		case indented && len(para) == 0 && !inList && (prevBlank || len(codeLines) > 0):
			codeLines = append(codeLines, line)
		default:
			if len(codeLines) > 0 || opens != "" || blockStart().MatchString(line) {
				flush() // a code span does not reach into another block
			}
			para = append(para, line)
			if oneLineBlock().MatchString(line) {
				flush()
			}
		}
		prevBlank = blank || closed
	}
	if fence != "" {
		// An unclosed fence would swallow whatever the caller renders next.
		writeCode()
	}
	flush()
	return defuseLinks(strings.Join(out, "\n")), fenced
}

// isBlank reports whether Markdown takes a line for blank.
func isBlank(line string) bool { return strings.Trim(line, " \t") == "" }

// pattern compiles a regular expression at its first use. Every program that links
// this package, such as skyls, would otherwise compile all of them when it starts.
func pattern(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

const reference = `&(#[0-9]{1,7}|#[xX][0-9A-Fa-f]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`

var (
	listItem     = pattern(`^\s*([-*+]|[0-9]{1,9}[.)])(\s|$)`)
	blockStart   = pattern(`^\s*([-#>|=*_+]|[0-9]{1,9}[.)])`)
	oneLineBlock = pattern(`^\s*([#|]|[-=*_][-=*_ \t]*$)`)
	autolink     = pattern(`^<((?i:https?|mailto):[^\s<>]*|[A-Za-z0-9][A-Za-z0-9.!#$%&'*+/=?^_{|}~-]*@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)>`)
	characterRef = pattern(`^` + reference)
	markup       = pattern(`<|` + reference) // what HTML reads as more than text
	bareLinkDef  = pattern(`^[ \t]*\[(?:\\.|[^]\\[])+\]:[ \t]*$`)
	scriptLink   = pattern(`\][(:]([\pZ\pC>]*(?i:javascript|vbscript|data)\\?:)`)
)

// defuseLinks turns the links and link definitions of Markdown that run a script
// into text. It works on the finished text, also in code, so that it does not depend
// on what is a link: a reference never begins its target. The scheme cannot hide
// behind a reference, because the finished text has none from the docstring.
func defuseLinks(s string) string {
	return scriptLink().ReplaceAllStringFunc(s, func(link string) string { return "]&#" + strconv.Itoa(int(link[1])) + ";" + link[2:] })
}

// backtickRun returns the length of the run of backticks at the start of s.
func backtickRun(s string) int {
	n := 0
	for n < len(s) && s[n] == '`' {
		n++
	}
	return n
}

// closingRun returns the offset in s of the first backtick run of exactly n
// backticks, or -1.
func closingRun(s string, n int) int {
	for i := 0; i < len(s); {
		off := strings.IndexByte(s[i:], '`')
		if off < 0 {
			return -1
		}
		i += off
		run := backtickRun(s[i:])
		if run == n {
			return i
		}
		i += run
	}
	return -1
}

// indexLastBacktickRuns returns the last start offset in s (at or after start)
// of each maximal backtick run length. Callers pass start immediately after a
// maximal backtick run, so s[start:] never splits a run.
func indexLastBacktickRuns(s string, start int) map[int]int {
	last := make(map[int]int)
	for i := start; i < len(s); {
		off := strings.IndexByte(s[i:], '`')
		if off < 0 {
			break
		}
		i += off
		run := backtickRun(s[i:])
		last[run] = i
		i += run
	}
	return last
}

// fenceOpen recognizes CommonMark opening fences (at most three spaces,
// at least three matching markers, and no backticks in a backtick info string).
func fenceOpen(line string) string {
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	if i > 3 || i == len(line) || (line[i] != '`' && line[i] != '~') {
		return ""
	}
	marker := line[i]
	j := i
	for j < len(line) && line[j] == marker {
		j++
	}
	if j-i < 3 || (marker == '`' && strings.ContainsRune(line[j:], '`')) {
		return ""
	}
	return line[i:j]
}

func fenceClose(line, fence string) bool {
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	if i > 3 {
		return false
	}
	j := i
	for j < len(line) && line[j] == fence[0] {
		j++
	}
	return j-i >= len(fence) && strings.Trim(line[j:], " \t") == ""
}

// EscapeMarkdown makes docstring prose safe in the hover text of an editor.
func EscapeMarkdown(s string) string {
	text, _ := escapeLines(s, plainCode)
	return text
}

// EscapeInlineMarkdown is EscapeMarkdown for text within a line; it flattens line breaks.
func EscapeInlineMarkdown(s string) string {
	return escapeInline(flattenNewlines.Replace(s), false, plainCode)
}
