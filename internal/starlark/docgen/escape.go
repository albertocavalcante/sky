package docgen

import (
	"regexp"
	"strings"
)

// escapeInline makes docstring text safe to embed in Markdown. Inline code
// spans are kept verbatim, so documented `code` still renders as code; outside
// them "<" and "&" are escaped (a docstring mentioning List<T> or <name> would
// otherwise be read as HTML and vanish), and a backtick run that never closes
// is backslash-escaped so it cannot swallow the text that follows. With cell
// set the result is also safe inside a table cell: "|" is escaped (also inside
// code spans, where GFM still splits cells) and line breaks become spaces.
func escapeInline(s string, cell bool) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		switch c := s[i]; c {
		case '`':
			n := backtickRun(s[i:])
			if end := closingRun(s[i+n:], n); end >= 0 {
				span := s[i : i+n+end+n]
				if cell {
					span = cellText(span)
				}
				b.WriteString(span)
				i += n + end + n
			} else {
				b.WriteString(strings.Repeat("\\`", n))
				i += n
			}
		case '\\':
			// A backslash-escaped "<" or "&" (or backslash) is literal
			// text in CommonMark; keep the pair so it stays inert.
			if i+1 < len(s) && (s[i+1] == '<' || s[i+1] == '&' || s[i+1] == '\\' || s[i+1] == '`') {
				b.WriteString(s[i : i+2])
				i += 2
			} else {
				b.WriteByte(c)
				i++
			}
		case '<':
			if n := autolinkLen(s[i:]); n > 0 {
				b.WriteString(plainOrCell(s[i:i+n], cell))
				i += n
			} else {
				b.WriteString("&lt;")
				i++
			}
		case '&':
			if n := characterRefLen(s[i:]); n > 0 {
				b.WriteString("&amp;")
			} else {
				b.WriteByte('&')
			}
			i++
		case 'h', 'w':
			if n := bareURLLen(s, i); n > 0 {
				b.WriteString(plainOrCell(s[i:i+n], cell))
				i += n
			} else {
				b.WriteByte(c)
				i++
			}
		case '|', '\n', '\r':
			switch {
			case c == '|' && cell:
				// A backslash before the pipe would pair with the escape
				// we add, so double the backslashes that precede it.
				cur := b.String()
				b.WriteString(strings.Repeat(`\`, len(cur)-len(strings.TrimRight(cur, `\`))))
				b.WriteString(`\|`)
			case cell:
				b.WriteByte(' ')
			default:
				b.WriteByte(c)
			}
			i++
			if c == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// cellText escapes pipes and flattens line breaks for a table cell.
func cellText(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	return strings.ReplaceAll(s, "|", `\|`)
}

// escapeBlock escapes multi-line docstring prose with escapeInline. Fenced
// code blocks pass through untouched. A line indented 4+ columns is an indented
// code block only when it does not continue a paragraph or a list item (that is,
// after a blank line outside any list); otherwise CommonMark treats it as
// paragraph text, which must be escaped like any other. Paragraphs are escaped
// as units so a code span may wrap lines.
//
// Where it is not certain that a line is code, it is escaped: that is only ugly,
// while a live tag is not. So a list, once begun, ends only with a line that is
// not indented and comes after a blank line or opens a fence.
func escapeBlock(s string) string {
	s = strings.ReplaceAll(s, "\r", "\n") // Markdown ends a line there too
	var out, para []string
	wrapped := false // a code span of this paragraph was taken to wrap lines
	flush := func() {
		if len(para) > 0 {
			text := strings.Join(para, "\n")
			wrapped = wrapped || codeSpanWraps(text)
			out = append(out, escapeInline(text, false))
			para = nil
		}
	}
	fence := ""
	prevBlank := true // start of input counts as a blank line
	inCode := false
	inList := false
	closedFence := false // the previous line closed a fenced block
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.Trim(line, " \t") // what Markdown takes for blank
		indented := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
		if fence == "" {
			item := listItem.MatchString(line)
			if item {
				flush()
				inList = true
			} else if inList && (prevBlank || fenceOpen(line) != "") && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && trimmed != "" {
				flush()
				inList = false
			}
		}
		switch {
		case fence != "":
			out = append(out, line)
			if fenceClose(line, fence) {
				fence = ""
				closedFence = true
			}
		case fenceOpen(line) != "" && inList:
			// List indentation changes fence boundaries. Escape the delimiter so
			// a later dedent cannot expose unchecked HTML as a new block.
			flush()
			out = append(out, escapeInline(strings.NewReplacer("`", "\\`", "~", "\\~").Replace(line), false))
			inCode = false
		case fenceOpen(line) != "":
			flush()
			fence = fenceOpen(line)
			out = append(out, line)
			inCode = false
		case trimmed == "":
			flush()
			out = append(out, line)
		case indented && len(para) == 0 && !inList && (prevBlank || inCode):
			out = append(out, line)
			inCode = true
		case strings.Contains(line, "<"):
			// HTML blocks can interrupt a paragraph even while an apparent
			// multiline code span is open. Isolate the line before escaping.
			flush()
			text := escapeInline(line, false)
			if wrapped {
				// If Markdown does not see that span as this did, say because
				// one of its lines is code, a backtick above may pair with one
				// here and end what looks like a code span on this line.
				text = strings.ReplaceAll(text, "<", "&lt;")
			}
			out = append(out, text)
			inCode = false
		default:
			inCode = false
			// A line that may begin a block of Markdown ends a code span that was
			// open before it, so it is not escaped together with the lines above.
			if blockStart.MatchString(line) {
				flush()
			}
			para = append(para, line)
			if oneLineBlock.MatchString(line) {
				flush()
			}
		}
		// A span cannot reach over a blank line or a fence.
		wrapped = wrapped && fence == "" && !closedFence && trimmed != ""
		prevBlank = trimmed == "" || closedFence
		closedFence = false
	}
	flush()
	if fence != "" {
		// An unclosed fence would swallow whatever the caller renders next.
		out = append(out, fence)
	}
	return strings.Join(out, "\n")
}

var (
	listItem     = regexp.MustCompile(`^\s*([-*+]|[0-9]{1,9}[.)])(\s|$)`)
	blockStart   = regexp.MustCompile(`^\s*([-#>|=*_+]|[0-9]{1,9}[.)])`)
	oneLineBlock = regexp.MustCompile(`^\s*([#|]|[-=*_][-=*_ \t]*$)`)
	autolink     = regexp.MustCompile(`^<((?i:https?|mailto):[^\s<>]*|[A-Za-z0-9.!#$%&'*+/=?^_{|}~-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)>`)
	characterRef = regexp.MustCompile(`^&(#[0-9]{1,7}|#[xX][0-9A-Fa-f]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)
	bareURL      = regexp.MustCompile(`^(https?://|www\.)[^\s<` + "`" + `]+`)
)

// codeSpanWraps reports whether a code span of s, as escapeInline reads it,
// reaches over more than one line.
func codeSpanWraps(s string) bool {
	for i := 0; i < len(s); {
		switch s[i] {
		case '\\':
			i += 2
		case '`':
			n := backtickRun(s[i:])
			end := closingRun(s[i+n:], n)
			if end < 0 {
				i += n
				continue
			}
			if strings.Contains(s[i+n:i+n+end], "\n") {
				return true
			}
			i += n + end + n
		default:
			i++
		}
	}
	return false
}

// autolinkLen returns the length of a <scheme:...> or <email> autolink at the
// start of s, or 0.
func autolinkLen(s string) int { return len(autolink.FindString(s)) }

// characterRefLen returns the length of an HTML character reference such as
// &lt; or &#60; at the start of s, or 0.
func characterRefLen(s string) int { return len(characterRef.FindString(s)) }

// bareURLLen returns the length of a bare http(s):// or www. URL starting at
// s[i] when it begins a word, or 0. Its "&" characters are left alone.
func bareURLLen(s string, i int) int {
	if i > 0 && s[i-1] != ' ' && s[i-1] != '\n' && s[i-1] != '\t' && s[i-1] != '(' {
		return 0
	}
	return len(bareURL.FindString(s[i:]))
}

func plainOrCell(s string, cell bool) string {
	if cell {
		return cellText(s)
	}
	return s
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
		if s[i] != '`' {
			i++
			continue
		}
		run := backtickRun(s[i:])
		if run == n {
			return i
		}
		i += run
	}
	return -1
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

// EscapeMarkdown makes docstring prose safe in Markdown while preserving code spans and blocks.
func EscapeMarkdown(s string) string { return escapeBlock(s) }

// EscapeInlineMarkdown escapes prose for an inline Markdown context, flattening line breaks.
func EscapeInlineMarkdown(s string) string {
	return escapeInline(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s), false)
}
