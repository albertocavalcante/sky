package docgen

import "strings"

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
		case '<':
			b.WriteString("&lt;")
			i++
		case '&':
			b.WriteString("&amp;")
			i++
		case '|', '\n', '\r':
			if cell {
				b.WriteString(cellText(string(c)))
			} else {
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

// escapeBlock escapes multi-line docstring prose with escapeInline. Fenced code
// blocks and indented code blocks (4+ spaces after dedenting) pass through
// untouched; paragraphs are escaped as units so a code span may wrap lines.
func escapeBlock(s string) string {
	var out, para []string
	flush := func() {
		if len(para) > 0 {
			out = append(out, escapeInline(strings.Join(para, "\n"), false))
			para = nil
		}
	}
	fence := ""
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case fence != "":
			out = append(out, line)
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			flush()
			fence = strings.Repeat(trimmed[:1], len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1])))
			out = append(out, line)
		case trimmed == "":
			flush()
			out = append(out, line)
		case strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t"):
			flush()
			out = append(out, line)
		default:
			para = append(para, line)
		}
	}
	flush()
	return strings.Join(out, "\n")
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
