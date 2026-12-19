// Package diffutil renders unified diffs that standard patch tools accept.
package diffutil

import (
	"fmt"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
)

const (
	contextLines = 3
	noNewline    = "\\ No newline at end of file\n"
)

// Unified returns a unified diff from a to b with three lines of context, or
// "" when the contents are equal. fromFile and toFile fill the "---" and "+++"
// header lines.
//
// Lines keep their terminators when compared, so a CRLF line differs from an
// LF line and a final line without a newline differs from the same text with
// one. A final line without a terminator is followed by git's
// "\ No newline at end of file" marker, which keeps the patch applicable with
// git apply and patch.
func Unified(fromFile, toFile string, a, b []byte) string {
	if string(a) == string(b) {
		return ""
	}
	la, lb := splitLines(string(a)), splitLines(string(b))
	groups := difflib.NewMatcher(la, lb).GetGroupedOpCodes(contextLines)
	if len(groups) == 0 {
		return ""
	}

	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", fromFile, toFile)
	for _, g := range groups {
		first, last := g[0], g[len(g)-1]
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", span(first.I1, last.I2), span(first.J1, last.J2))
		for _, op := range g {
			switch op.Tag {
			case 'e':
				writeLines(&out, ' ', la[op.I1:op.I2])
			case 'd':
				writeLines(&out, '-', la[op.I1:op.I2])
			case 'i':
				writeLines(&out, '+', lb[op.J1:op.J2])
			case 'r':
				writeLines(&out, '-', la[op.I1:op.I2])
				writeLines(&out, '+', lb[op.J1:op.J2])
			}
		}
	}
	return out.String()
}

// splitLines splits s after each "\n", keeping the terminators. Unlike
// difflib.SplitLines it does not invent a terminator for the last line.
func splitLines(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// writeLines emits each line with the given prefix, adding the marker after a
// line that has no terminator.
func writeLines(out *strings.Builder, prefix byte, lines []string) {
	for _, l := range lines {
		out.WriteByte(prefix)
		out.WriteString(l)
		if !strings.HasSuffix(l, "\n") {
			out.WriteString("\n" + noNewline)
		}
	}
}

// span formats a hunk range for the half-open line interval [start, end)
// the way unified diffs do: 1-based start, length omitted when it is 1, and an
// empty range placed on the line before it.
func span(start, end int) string {
	begin, length := start+1, end-start
	switch length {
	case 1:
		return fmt.Sprint(begin)
	case 0:
		begin--
	}
	return fmt.Sprintf("%d,%d", begin, length)
}
