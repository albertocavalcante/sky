package docgen

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

const live = "<kbd>x</kbd>"

// htmlDocstrings puts live at every indentation in every kind of place.
func htmlDocstrings() map[string]string {
	indents := []string{"\t", "\t\t", "\t\t\t", " \t", "  \t", "   \t", "\t ", "\t  ", "\t    ", "  \t  ", " \t \t"}
	for n := range 13 {
		indents = append(indents, strings.Repeat(" ", n))
	}
	// X stands for the indented HTML. The lines are relative to their section.
	places := map[string]string{
		"first":                "Xmore",
		"first, deeper":        "X",
		"later":                "text\nXmore",
		"later, deeper":        "text\nX\n  more",
		"after blank":          "text\n\nXmore",
		"in fence":             "text\n```\nXcode\n```",
		"in unclosed fence":    "text\n```\nXcode",
		"after fence":          "text\n```\ncode\n```\nXmore",
		"after fence, blank":   "text\n```\ncode\n```\n\nXmore",
		"first fence":          "```\ncode\n```\nXmore",
		"in item":              "text\n- item\nXmore",
		"after item and blank": "- item\n\nXmore",
		"item fence":           "- item\n  ```\nXcode\n  ```",
		"code span":            "`a\nXb`",
		"tilde":                "~~~\ncode\n~~~\nXmore",
	}
	docs := make(map[string]string)
	for place, lines := range places {
		for _, indent := range indents {
			// Inline is the text behind "name:", or else the lines below it.
			for _, inline := range []bool{true, false} {
				for _, deeper := range []int{0, 6} {
					body := strings.Split(strings.ReplaceAll(lines, "X", indent+live+"\n"), "\n")
					name := fmt.Sprintf("%s, %q, inline %v, deeper %d", place, indent, inline, deeper)
					entry := "  E1:"
					rest := body
					if inline {
						entry += " " + strings.TrimLeft(body[0], " \t")
						rest = body[1:]
					}
					for i, line := range rest {
						pad := "    "
						if i == 0 && !inline {
							pad += strings.Repeat(" ", deeper)
						}
						rest[i] = pad + line
					}
					entries := entry + "\n" + strings.Join(rest, "\n") + "\n  E2: last\n"
					docs["Args, "+name] = "Doc.\n\nArgs:\n" + entries
					docs["Raises, "+name] = "Doc.\n\nRaises:\n" + entries
					if inline && deeper == 0 {
						docs["Returns, "+name] = "Doc.\n\nReturns:\n  " + strings.ReplaceAll(strings.Join(body, "\n"), "\n", "\n  ") + "\n"
						docs["description, "+name] = "Doc.\n\n" + strings.Join(body, "\n") + "\n"
					}
				}
			}
		}
	}
	return docs
}

// HTML in a docstring is text. It may only stand unescaped where Markdown shows
// it as it is: in a fenced or indented code block, or in a code span.
func TestNoLiveHTML(t *testing.T) {
	docs := htmlDocstrings()
	failed := 0
	for name, docstring := range docs {
		var out strings.Builder
		renderParsedDocstring(&out, FunctionDoc{Name: "f", Docstring: docstring, Parsed: ParseDocstring(docstring)})
		if line := liveLine(out.String()); line != "" {
			if failed++; failed <= 5 {
				t.Errorf("%s: live %q\n%q\n%s", name, line, docstring, out.String())
			}
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d docstrings", failed, len(docs))
	}
}

// liveLine returns a line of out whose HTML a browser would see, or "". It knows
// only the Markdown that these docstrings make.
func liveLine(out string) string {
	column := 0 // where the content of the current list item starts
	fence := ""
	code, blank, span := false, true, false
	for _, line := range strings.Split(out, "\n") {
		spaces := len(line) - len(strings.TrimLeft(line, " "))
		text := line[spaces:]
		if fence != "" {
			if spaces-column < 4 && fenceClose(text, fence) {
				fence, blank = "", true
			}
			continue
		}
		if text == "" {
			blank = true
			continue
		}
		if spaces < column && !strings.HasPrefix(text, "- ") {
			column = 0
		}
		if listItem().MatchString(text) && spaces-column < 4 {
			column = spaces + 2
			spaces, text = column, strings.TrimLeft(text[2:], " ")
		}
		if f := fenceOpen(text); f != "" && spaces-column < 4 {
			fence, code, span = f, false, false
			continue
		}
		// A tab goes to the next multiple of 4.
		width := spaces
		for _, c := range text {
			if c == '\t' {
				width += 4 - width%4
			} else if c == ' ' {
				width++
			} else {
				break
			}
		}
		code = width-column >= 4 && (blank || code)
		blank = false
		if code {
			continue
		}
		// Cells are one line; elsewhere a code span may go on to the next one.
		for i := 0; i < len(text); i++ {
			switch {
			case strings.HasPrefix(text[i:], "<pre><code"):
				if end := strings.Index(text[i:], "</code></pre>"); end >= 0 {
					i += end
				}
			case text[i] == '`':
				span = !span
			case !span && strings.HasPrefix(text[i:], "<kbd"):
				return line
			}
		}
		if strings.HasPrefix(line, "|") {
			span = false
		}
	}
	return ""
}

// Where it is not certain that Markdown reads a line as code, it is escaped. A
// list goes on over wrapped lines and lines that a deeper list item does not
// have, so a later indented line may be its text. A line that begins a block
// ends a code span which seemed to reach over it.
func TestNoLiveHTMLAfterList(t *testing.T) {
	for _, entry := range []string{
		"  E:\n    - one\n    wrapped\n\n        <kbd>x</kbd>\n",
		"  E: - item\n\n       x\n       ~~~\n    <kbd>x</kbd>\n",
		"  E:\n    - a\n    ``` <kbd>x</kbd>\n",
		"  E:\n    - a\n    \u00a0\n        <kbd>x</kbd>\n",
		"  E: a `\r\r  <kbd>x</kbd> `\n",
		"  E:\n    -\n      ```\n    - <kbd>x</kbd>\n",
		"  E:\n    b`\n    -\n    `a\n    `<kbd>x</kbd>`\n",
		"  E:\n    b`\n    # h `\n    `<kbd>x</kbd>`\n",
	} {
		docstring := "Doc.\n\nRaises:\n" + entry
		var out strings.Builder
		renderParsedDocstring(&out, FunctionDoc{Name: "f", Parsed: ParseDocstring(docstring)})
		var h string
		for _, line := range strings.Split(out.String(), "\n") {
			if at := strings.Index(line, "<kbd"); at >= 0 && strings.Count(line[:at], "`")%2 == 0 {
				h = line
			}
		}
		if h != "" {
			t.Errorf("%q: live %q in:\n%s", docstring, h, out.String())
		}
	}
}

// The patterns are compiled at their first use, so a broken one would not fail at start.
func TestPatternsCompile(t *testing.T) {
	for _, pattern := range []func() *regexp.Regexp{
		listItem, blockStart, oneLineBlock, autolink, characterRef,
		markup, bareLinkDef, scriptLink, sectionRegex, typedArgRegex,
	} {
		pattern()
	}
}
