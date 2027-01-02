package docgen

import (
	"strings"
)

// cellBlock renders the description of an argument in a table cell, which is a
// single line: what Markdown would join is joined, and every other line break is
// written as HTML. Fenced code becomes <pre>.
func cellBlock(s string) string {
	var b, run strings.Builder // run is prose that Markdown joins to one line
	sep := ""                  // to write before the next run
	flush := func() {
		if run.Len() > 0 {
			b.WriteString(escapeInline(run.String(), true, htmlCode))
			run.Reset()
		}
	}
	// breakLine ends the run; a paragraph break is not weakened to a line break.
	breakLine := func(with string) {
		flush()
		if b.Len() > 0 && len(with) > len(sep) {
			sep = with
		}
	}
	inList, indented := false, false
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	lines := strings.Split(s, "\n")
	for i := 0; i < len(lines); i++ {
		text := strings.TrimLeft(lines[i], " \t")
		indent := len(lines[i]) - len(text)
		if fence := fenceOpen(text); fence != "" {
			flush()
			var code []string
			for i++; i < len(lines) && !fenceClose(strings.TrimLeft(lines[i], " \t"), fence); i++ {
				// The code loses the indentation of its fence.
				cut := min(indent, len(lines[i])-len(strings.TrimLeft(lines[i], " ")))
				code = append(code, codeText(lines[i][cut:]))
			}
			b.WriteString(preOpen(text[len(fence):]) + strings.Join(code, "&#10;") + "</code></pre>")
			sep, indented = "", false
			continue
		}
		if text == "" {
			breakLine("<br><br>")
			continue
		}
		item := listItem().MatchString(text)
		lead := "" // the indentation to show
		switch {
		case indent > 1 && (item || !inList): // one space is a slip
			breakLine("<br>")
			lead = strings.Repeat("&nbsp;", indent)
		case item || indented || strings.ContainsRune("|>#", rune(text[0])):
			breakLine("<br>")
		}
		// An indented line that is no item continues the item before it.
		inList = item || inList && (indent > 0 || sep == "")
		indented = indent > 1 && !inList

		b.WriteString(sep + lead) // only a new line has either
		sep = ""
		if run.Len() > 0 {
			run.WriteByte(' ')
		}
		run.WriteString(text)
	}
	flush()
	return b.String()
}

func preOpen(info string) string {
	if fields := strings.Fields(info); len(fields) > 0 {
		return `<pre><code class="language-` + codeText(fields[0]) + `">`
	}
	return "<pre><code>"
}

// Markdown still reads what is between inline HTML tags, so the characters that
// mean something to it are written as references, like those of HTML. Package
// html would add its table of all entities to the binaries.
var codeReferences = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;",
	"*", "&#42;", "_", "&#95;", "`", "&#96;", "[", "&#91;", "]", "&#93;",
	`\`, "&#92;", "~", "&#126;", "|", "&#124;",
)

func codeText(line string) string { return codeReferences.Replace(line) }
