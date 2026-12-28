// Package mdfence quotes arbitrary text for Markdown: code-fence delimiters
// that the text cannot terminate early, inline code spans, and HTML-safe text.
package mdfence

import "strings"

var lineBreaks = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// htmlText escapes the same five characters as html.EscapeString. Importing
// package html would link its multi-kilobyte entity tables into every binary
// that renders Markdown (see docs/binary-size.md).
var htmlText = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&#34;",
	"'", "&#39;",
)

// Fence returns a backtick fence for a fenced code block holding content: one
// backtick longer than the longest backtick run in content, and at least
// three, so that content (for example a failure message that itself contains
// ```) cannot close the block and leak into the surrounding Markdown.
func Fence(content string) string {
	return strings.Repeat("`", max(3, longestRun(content)+1))
}

// Starlark returns a complete fenced Starlark block with a trailing newline.
func Starlark(content string) string {
	fence := Fence(content)
	return fence + "starlark\n" + content + "\n" + fence + "\n"
}

// Code returns s as a Markdown inline code span. Line breaks become spaces
// (a span cannot hold them) and the delimiter is longer than any backtick run
// in s, padded with spaces when s starts or ends with a backtick.
func Code(s string) string {
	s = lineBreaks.Replace(s)
	if s == "" {
		return "<code></code>"
	}
	delim := strings.Repeat("`", longestRun(s)+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || (strings.HasPrefix(s, " ") && strings.HasSuffix(s, " ") && strings.Trim(s, " ") != "") {
		s = " " + s + " "
	}
	return delim + s + delim
}

// HTMLText returns s safe to place inside an HTML element within Markdown:
// markup characters are escaped and line breaks become spaces.
func HTMLText(s string) string {
	return htmlText.Replace(lineBreaks.Replace(s))
}

func longestRun(s string) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}
