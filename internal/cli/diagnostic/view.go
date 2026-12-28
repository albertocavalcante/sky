// Package diagnostic renders optional source views for command-line reports.
package diagnostic

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/term"
)

// Span uses one-based code-point columns and an exclusive end.
type Span struct{ Line, Column, EndLine, EndColumn int }

type Finding struct {
	Path, Severity, Code, Message, Help string
	Primary, Related                    Span
	Label                               string
	// ContextOnly shows unmarked source for a parser position with no known end.
	ContextOnly bool
}

// Source holds only the lines needed to render this file's findings.
type Source map[int]sourceLine

// Capture copies from the analyzed bytes. Check accepts bare CR as a newline,
// while lint counts LF only.
func (v View) Capture(data []byte, findings []Finding, universal bool) Source {
	want := make(map[int]bool)
	for _, f := range findings {
		want[f.Primary.Line] = true
		if f.Related.Line > 0 {
			want[f.Related.Line] = true
		} else if f.Primary.Line > 1 {
			want[f.Primary.Line-1] = true
		}
	}
	lines := make(Source)
	var styles []style
	if v.Color && len(want) > 0 {
		styles = syntaxStyles(data)
	}
	save := func(n int, raw []byte) {
		line := sourceLine{text: string(raw)}
		if styles != nil {
			offset := len(styles) - len(data)
			line.styles = slices.Clone(styles[offset : offset+len(raw)])
		}
		lines[n] = line
	}
	for n := 1; len(lines) < len(want); n++ {
		var end int
		if universal {
			end = bytes.IndexAny(data, "\r\n")
		} else {
			end = bytes.IndexByte(data, '\n')
		}
		if end < 0 {
			if want[n] {
				save(n, data)
			}
			break
		}
		if want[n] {
			save(n, bytes.TrimSuffix(data[:end], []byte{'\r'}))
		}
		if universal && data[end] == '\r' && end+1 < len(data) && data[end+1] == '\n' {
			end++
		}
		data = data[end+1:]
	}
	return lines
}

type View struct {
	Width        int
	Color, Links bool
}

// New inspects only the stream receiving the report.
func New(w io.Writer, color string, links bool) View {
	auto := color == "auto" && os.Getenv("NO_COLOR") == ""
	force := os.Getenv("FORCE_COLOR")
	v := View{Width: 80, Color: color == "always" || auto && force != "" && force != "0"}
	if f, ok := w.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if cols, _, err := term.GetSize(int(f.Fd())); err == nil && cols > 0 {
			v.Width = cols
		}
		if os.Getenv("TERM") != "dumb" {
			v.Links = links
			v.Color = v.Color || auto
		}
	}
	return v
}

func (v View) paint(sgr, text string) string {
	if v.Color {
		return "\x1b[" + sgr + "m" + text + "\x1b[0m"
	}
	return text
}

// Plain keeps untrusted fields from injecting terminal or bidi controls.
func Plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
}

func (v View) location(f Finding) string {
	path := Plain(f.Path)
	suffix := ""
	if f.Primary.Line > 0 {
		suffix += ":" + strconv.Itoa(f.Primary.Line)
	}
	if f.Primary.Column > 0 {
		suffix += ":" + strconv.Itoa(f.Primary.Column)
	}
	if limit := v.Width - 6 - len(suffix); limit > 0 && uniseg.StringWidth(path) > limit {
		g := uniseg.NewGraphemes(path)
		remaining := uniseg.StringWidth(path)
		full := path
		for remaining > limit-1 && g.Next() {
			remaining -= g.Width()
			_, end := g.Positions()
			path = full[end:]
		}
		path = "…" + path
	}
	if v.Links && path == f.Path && filepath.IsLocal(path) && filepath.Clean(path) == path {
		if abs, err := filepath.Abs(path); err == nil && strings.HasPrefix(abs, "/") {
			u := url.URL{Scheme: "file", Path: abs}
			path = "\x1b]8;;" + u.String() + "\x1b\\" + path + "\x1b]8;;\x1b\\"
		}
	}
	return path + suffix
}

func (v View) Render(f Finding, src Source) string {
	var b strings.Builder
	color := "36"
	switch f.Severity {
	case "error":
		color = "31"
	case "warning":
		color = "33"
	}
	heading := Plain(f.Severity)
	if f.Code != "" {
		heading += "[" + Plain(f.Code) + "]"
	}
	v.paragraph(&b, heading, color, f.Message)
	if location := v.location(f); location != "" {
		fmt.Fprintf(&b, "  --> %s\n", location)
	}

	digits := len(strconv.Itoa(max(f.Primary.Line, f.Related.Line)))
	if v.Width >= digits+16 {
		if f.ContextOnly {
			v.context(&b, src, f.Primary, digits)
		} else if row, ok := v.row(src, f.Primary, digits, color, "^", ""); ok {
			if f.Related.Line > 0 {
				if earlier, ok := v.row(src, f.Related, digits, "36", "-", f.Label); ok {
					b.WriteString(earlier)
					if f.Related.Line+1 < f.Primary.Line {
						b.WriteString("  ...\n")
					}
				}
			} else if n := f.Primary.Line - 1; n > 0 {
				if prior := src[n]; strings.TrimSpace(prior.text) != "" && utf8.ValidString(prior.text) {
					if !v.Color {
						prior.styles = nil
					}
					text, cells := expand(prior)
					if cells <= v.Width-digits-3 {
						fmt.Fprintf(&b, "%*d | %s\n", digits, n, text)
					}
				}
			}
			b.WriteString(row)
		}
	}
	if f.Help != "" {
		v.paragraph(&b, "help", "36", f.Help)
	}
	return b.String()
}

// context shows the end of the preceding line and the parser position.
// A position may point just beyond the last rune, including on an empty line.
func (v View) context(b *strings.Builder, src Source, pos Span, digits int) {
	line, ok := src[pos.Line]
	if !ok || !utf8.ValidString(line.text) || pos.Column < 1 || pos.Column > utf8.RuneCountInString(line.text)+1 {
		return
	}
	write := func(n int, line sourceLine, target int) {
		if !v.Color {
			line.styles = nil
		}
		limit := v.Width - digits - 3
		text, _, width := excerpt(line, target, target+1, limit)
		if width == 0 {
			// Empty lines and zero-width graphemes have no marker cells.
			var cells int
			text, cells = expand(line)
			if cells > limit {
				return
			}
		}
		fmt.Fprintf(b, "%*d | %s\n", digits, n, text)
	}
	if prior, ok := src[pos.Line-1]; ok && utf8.ValidString(prior.text) {
		write(pos.Line-1, prior, utf8.RuneCountInString(prior.text)-1)
	}
	write(pos.Line, line, min(pos.Column-1, utf8.RuneCountInString(line.text)-1))
}

func (v View) paragraph(b *strings.Builder, label, color, message string) {
	b.WriteString(v.paint(color, label))
	used := uniseg.StringWidth(label)
	space := "  "
	for _, word := range strings.Fields(Plain(message)) {
		size := uniseg.StringWidth(word)
		if used+len(space)+size > v.Width {
			b.WriteString("\n  ")
			used = 2
		} else {
			b.WriteString(space)
			used += len(space)
		}
		if size+used <= v.Width {
			b.WriteString(word)
			used += size
		} else {
			g := uniseg.NewGraphemes(word)
			for g.Next() {
				if used > 2 && used+g.Width() > v.Width {
					b.WriteString("\n  ")
					used = 2
				}
				b.WriteString(g.Str())
				used += g.Width()
			}
		}
		space = " "
	}
	b.WriteByte('\n')
}

func (v View) row(src Source, s Span, digits int, color, mark, label string) (string, bool) {
	line, ok := src[s.Line]
	if !ok || s.Column <= 0 || s.EndLine != s.Line || s.EndColumn <= s.Column || !utf8.ValidString(line.text) || s.EndColumn-1 > utf8.RuneCountInString(line.text) {
		return "", false
	}
	if !v.Color {
		line.styles = nil
	}
	text, left, width := excerpt(line, s.Column-1, s.EndColumn-1, v.Width-digits-3)
	if width == 0 {
		return "", false
	}
	marker := strings.Repeat(mark, width)
	if label != "" && digits+3+left+width+1+uniseg.StringWidth(label) <= v.Width {
		marker += " " + Plain(label)
	}
	return fmt.Sprintf("%*d | %s\n%*s | %s%s\n", digits, s.Line, text, digits, "", strings.Repeat(" ", left), v.paint(color, marker)), true
}

// Messages strips control sequences from rich-mode status and error messages,
// including paths and dialect warnings. Preserve the final newline of a record.
type Messages struct{ Out io.Writer }

func (m Messages) Write(p []byte) (int, error) {
	text, newline := strings.CutSuffix(string(p), "\n")
	text = Plain(text)
	if newline {
		text += "\n"
	}
	if _, err := io.WriteString(m.Out, text); err != nil {
		return 0, err
	}
	return len(p), nil
}
