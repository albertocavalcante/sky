// Package diffutil renders unified diffs that standard patch tools accept.
package diffutil

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
)

const (
	contextLines = 3
	noNewline    = "\\ No newline at end of file\n"
)

// UnifiedFile diffs the contents of the file at path and names it the way git
// does. Pass the path as the user gave it. A path inside the working directory
// (relative, or absolute below it) gets git's a/ and b/ prefixes, so the output
// applies with a plain "git apply" (or "patch -p1") from that directory. git
// apply rejects absolute and ".."-leading names outright, so a file outside the
// working directory is named as given, slash-separated and unprefixed, which
// is readable but not portably appliable (git apply refuses it, GNU patch
// refuses ".." names, BSD patch -p0 accepts it). Stdin-style names such as "<stdin>" are kept as is.
// Names with control characters, quotes or backslashes are C-quoted as git does.
func UnifiedFile(path string, a, b []byte) string {
	from, to := headerNames(path)
	// A tab terminates an unquoted filename containing spaces for patch.
	if strings.Contains(from, " ") {
		from += "\t"
	}
	if strings.Contains(to, " ") {
		to += "\t"
	}
	return Unified(from, to, a, b)
}

func headerNames(path string) (from, to string) {
	if strings.HasPrefix(path, "<") {
		return path, path
	}
	name := filepath.Clean(path)
	if filepath.IsAbs(name) {
		wd, err := os.Getwd()
		if err != nil {
			return unprefixed(name)
		}
		rel, ok := within(wd, name)
		if !ok {
			// The working directory or the file may be spelled through a symlink.
			rwd, err1 := filepath.EvalSymlinks(wd)
			rname, err2 := filepath.EvalSymlinks(name)
			if err1 == nil && err2 == nil {
				rel, ok = within(rwd, rname)
			}
		}
		if !ok {
			return unprefixed(name)
		}
		name = rel
	} else if outside(name) {
		return unprefixed(name)
	}
	name = filepath.ToSlash(name)
	return quote("a/" + name), quote("b/" + name)
}

// within returns name relative to dir, and whether it lies inside dir.
func within(dir, name string) (string, bool) {
	rel, err := filepath.Rel(dir, name)
	if err != nil || outside(rel) {
		return "", false
	}
	return rel, true
}

func unprefixed(name string) (from, to string) {
	q := quote(filepath.ToSlash(name))
	return q, q
}

// outside reports whether a cleaned relative path leaves its base directory.
func outside(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// quote returns name unchanged, or as a C-style double-quoted string when it
// contains a byte git would quote (control characters, '"' or '\\').
func quote(name string) string {
	plain := true
	for i := 0; i < len(name); i++ {
		if c := name[i]; c < 0x20 || c == 0x7f || c == '"' || c == '\\' {
			plain = false
			break
		}
	}
	if plain {
		return name
	}
	var sb strings.Builder
	sb.WriteByte('"')
	for i := 0; i < len(name); i++ {
		switch c := name[i]; c {
		case '\a':
			sb.WriteString(`\a`)
		case '\b':
			sb.WriteString(`\b`)
		case '\t':
			sb.WriteString(`\t`)
		case '\n':
			sb.WriteString(`\n`)
		case '\v':
			sb.WriteString(`\v`)
		case '\f':
			sb.WriteString(`\f`)
		case '\r':
			sb.WriteString(`\r`)
		case '"':
			sb.WriteString(`\"`)
		case '\\':
			sb.WriteString(`\\`)
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&sb, `\%03o`, c)
			} else {
				sb.WriteByte(c)
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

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
	if bytes.Equal(a, b) {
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
