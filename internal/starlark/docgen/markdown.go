package docgen

import (
	"cmp"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/albertocavalcante/sky/internal/mdfence"
)

// MarkdownOptions configures markdown rendering.
type MarkdownOptions struct {
	// Title is the document title (defaults to filename).
	Title string

	// IncludeTableOfContents adds a table of contents.
	IncludeTableOfContents bool

	// IncludeSourceLinks adds links to source lines.
	IncludeSourceLinks bool

	// SourceBaseURL is the base URL for source links.
	SourceBaseURL string
}

// DefaultMarkdownOptions returns sensible defaults.
func DefaultMarkdownOptions() MarkdownOptions {
	return MarkdownOptions{
		IncludeTableOfContents: true,
		IncludeSourceLinks:     false,
	}
}

// RenderMarkdown renders module documentation as Markdown.
func RenderMarkdown(w io.Writer, doc *ModuleDoc, opts MarkdownOptions) error {
	ew := &errorWriter{writer: w}
	w = ew
	title := opts.Title
	if title == "" {
		title = filepath.Base(doc.File)
	}

	// Header
	writef(w, "# %s\n\n", escapeTitle(title))

	// Module docstring
	if doc.Docstring != "" {
		writef(w, "%s\n\n", escapeBlock(doc.Docstring))
	}

	// Table of contents
	if opts.IncludeTableOfContents && (len(doc.Functions) > 0 || len(doc.Globals) > 0) {
		writeln(w, "## Contents\n")

		if len(doc.Functions) > 0 {
			writeln(w, "### Functions\n")
			// The fixed headings above the function headings take their slugs
			// first: Contents, Functions (twice: here and below) and, with
			// globals, Variables.
			seen := map[string]int{}
			uniqueAnchor(title, seen)
			uniqueAnchor("Contents", seen)
			uniqueAnchor("Functions", seen)
			if len(doc.Globals) > 0 {
				uniqueAnchor("Variables", seen)
			}
			uniqueAnchor("Functions", seen)
			for _, fn := range doc.Functions {
				writef(w, "- [%s](#%s)\n", mdfence.Code(fn.Name), uniqueAnchor(fn.Name, seen))
			}
			writeln(w, "")
		}

		if len(doc.Globals) > 0 {
			writeln(w, "### Variables\n")
			for _, g := range doc.Globals {
				writef(w, "- %s\n", mdfence.Code(g.Name))
			}
			writeln(w, "")
		}

		writeln(w, "---\n")
	}

	// Functions
	if len(doc.Functions) > 0 {
		writeln(w, "## Functions\n")

		for _, fn := range doc.Functions {
			renderFunctionMarkdown(w, fn, opts)
		}
	}

	// Globals
	if len(doc.Globals) > 0 {
		writeln(w, "## Variables\n")

		for _, g := range doc.Globals {
			writef(w, "### %s\n\n", mdfence.Code(g.Name))
			if g.Value != "" && g.Value != "..." {
				target := cmp.Or(g.Target, g.Name)
				if g.Type != "" && g.Target == "" {
					target += ": " + g.Type
				}
				writeCode(w, target+" = "+g.Value)
			}
		}
	}

	return ew.err
}

// renderFunctionMarkdown renders a single function's documentation.
func renderFunctionMarkdown(w io.Writer, fn FunctionDoc, opts MarkdownOptions) {
	// Function header with signature
	writef(w, "### %s\n\n", mdfence.Code(fn.Name))

	// Signature
	sig := Signature(fn)
	writeCode(w, sig)

	// Source link
	if opts.IncludeSourceLinks && opts.SourceBaseURL != "" {
		writef(w, "*Defined at [line %d](%s#L%d)*\n\n", fn.Line, opts.SourceBaseURL, fn.Line)
	}

	// Docstring content
	if fn.Parsed != nil && fn.Parsed.HasDocumentation() {
		renderParsedDocstring(w, fn)
	} else if fn.Docstring != "" {
		writef(w, "%s\n\n", escapeBlock(fn.Docstring))
	}

	writeln(w, "---\n")
}

// Signature returns the signature of fn, with the types that the source writes.
func Signature(fn FunctionDoc) string {
	var params []string
	for _, p := range fn.Params {
		param, equals := p.Name, "="
		if p.Type != "" {
			param, equals = param+": "+p.Type, " = "
		}
		if p.HasDefault {
			param += equals + p.Default
		}
		params = append(params, param)
	}
	result := ""
	if fn.ReturnType != "" {
		result = " -> " + fn.ReturnType
	}
	return fmt.Sprintf("def %s%s(%s)%s", fn.Name, fn.TypeParams, strings.Join(params, ", "), result)
}

// renderParsedDocstring renders a parsed docstring with sections.
func renderParsedDocstring(w io.Writer, fn FunctionDoc) {
	p := fn.Parsed

	if p.Summary != "" {
		writef(w, "%s\n\n", escapeBlock(p.Summary))
	}
	if p.Description != "" {
		writef(w, "%s\n\n", escapeBlock(p.Description))
	}

	rows := argRows(fn)
	if len(rows) > 0 || p.ArgsText != "" {
		writeln(w, "**Arguments:**\n")
		if p.ArgsText != "" {
			writef(w, "%s\n\n", escapeBlock(p.ArgsText))
		}
	}
	if len(rows) > 0 {
		writeln(w, "| Name | Description |")
		writeln(w, "|------|-------------|")
		for _, row := range rows {
			writef(w, "| %s | %s |\n", row.name, row.desc)
		}
		writeln(w, "")
	}

	if p.Returns != "" {
		writeln(w, "**Returns:**\n")
		writef(w, "%s\n\n", escapeBlock(p.Returns))
	}

	if p.Yields != "" {
		writeln(w, "**Yields:**\n")
		writef(w, "%s\n\n", escapeBlock(p.Yields))
	}

	if len(p.Raises) > 0 || p.RaisesText != "" {
		writeln(w, "**Raises:**\n")
		if p.RaisesText != "" {
			writef(w, "%s\n\n", escapeBlock(p.RaisesText))
		}
		for _, name := range sortedKeys(p.Raises) {
			writef(w, "- %s: %s\n", codeSpan(name), itemBlock(p.Raises[name]))
		}
		writeln(w, "")
	}

	if p.Example != "" {
		writeln(w, "**Example:**\n")
		writeCode(w, p.Example)
	}

	// Note, Warning, Deprecated, Todo, See Also
	for _, sec := range []struct{ title, body string }{
		{"Note", p.Note},
		{"Warning", p.Warning},
		{"Deprecated", p.Deprecated},
		{"Todo", p.Todo},
		{"See Also", p.SeeAlso},
	} {
		if sec.body != "" {
			writef(w, "**%s:**\n\n", sec.title)
			writef(w, "> %s\n\n", strings.ReplaceAll(escapeBlock(sec.body), "\n", "\n> "))
		}
	}
}

// argRow is one rendered row of the arguments table; both cells are already
// Markdown-safe.
type argRow struct{ name, desc string }

// itemBlock renders text that follows "- name: " in a list, where the lines
// after the first belong to the item if they are indented.
//
// The indentation decides what Markdown reads as code, which escapeBlock keeps
// as it is, so it must be the same here as in the list. The first line stands
// behind the name, where it cannot be code. A tab goes to another column once
// its line is indented, so the indentation is written with spaces.
func itemBlock(s string) string {
	lines := strings.Split(strings.TrimLeft(strings.ReplaceAll(s, "\r", "\n"), " \t\n"), "\n")
	for i, line := range lines {
		lines[i] = spaceIndent(line)
	}
	s = strings.Join(lines, "\n")
	first := lines[0]
	block := escapeBlock(s)
	if listItem.MatchString(first) || fenceOpen(first) != "" {
		block = "\n" + block // it does not start in the middle of a line
	}
	lines = strings.Split(block, "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = "  " + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

// spaceIndent writes the indentation of a line with spaces, with a tab stop
// every 4 columns as in Markdown.
func spaceIndent(line string) string {
	column := 0
	for i, c := range line {
		switch c {
		case ' ':
			column++
		case '\t':
			column += 4 - column%4
		default:
			return strings.Repeat(" ", column) + line[i:]
		}
	}
	return line
}

// codeSpan writes a name or a value as code. A "<" in it is never written as it is,
// because the text before it decides whether Markdown sees a code span.
func codeSpan(s string) string {
	if markup.MatchString(s) {
		return htmlCode("", s)
	}
	return mdfence.Code(s)
}

// argRows lists the signature parameters in order, then documented arguments
// that are not parameters, sorted by name. A parameter written *args or
// **kwargs matches an Args entry named with or without its stars.
func argRows(fn FunctionDoc) []argRow {
	var rows []argRow
	used := make(map[string]bool)
	for _, param := range fn.Params {
		if param.Name == "*" { // keyword-only marker, not an argument
			continue
		}
		desc, key, ok := lookupArg(fn.Parsed.Args, param.Name)
		if ok {
			used[key] = true
		}
		cell := cellBlock(desc)
		if desc == "" {
			cell = "*No description*"
		}
		if param.HasDefault {
			cell += " (default: " + cellText(codeSpan(param.Default)) + ")"
		}
		rows = append(rows, argRow{cellText(codeSpan(param.Name)), cell})
	}
	for _, name := range sortedKeys(fn.Parsed.Args) {
		if !used[name] {
			rows = append(rows, argRow{cellText(codeSpan(name)), cellBlock(fn.Parsed.Args[name])})
		}
	}
	return rows
}

// lookupArg finds the documentation of a parameter, accepting the documented
// name with or without the parameter's leading stars. key is the Args key hit.
func lookupArg(args map[string]string, param string) (desc, key string, ok bool) {
	bare := strings.TrimLeft(param, "*")
	for _, k := range []string{param, bare, "*" + bare, "**" + bare} {
		if d, found := args[k]; found {
			return d, k, true
		}
	}
	return "", "", false
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// writeCode writes content as a fenced Python code block whose fence is longer
// than any backtick run in the content.
func writeCode(w io.Writer, content string) {
	fence := mdfence.Fence(content)
	writef(w, "%spython\n%s\n%s\n\n", fence, content, fence)
}

// uniqueAnchor returns the heading anchor for name; as on GitHub, the nth
// repeat of a heading gets the suffix -(n-1).
func uniqueAnchor(name string, seen map[string]int) string {
	anchor := toAnchor(name)
	n := seen[anchor]
	seen[anchor]++
	if n == 0 {
		return anchor
	}
	return fmt.Sprintf("%s-%d", anchor, n)
}

// toAnchor converts a name to a markdown anchor. GitHub keeps underscores.
func toAnchor(name string) string {
	var out strings.Builder
	name = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(name)
	for _, r := range strings.ToLower(name) {
		switch {
		case unicode.IsLetter(r), unicode.IsNumber(r), unicode.IsMark(r), r == '_', r == '-':
			out.WriteRune(r)
		case r == ' ':
			out.WriteByte('-')
		}
	}
	return out.String()
}

func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, s string) {
	_, _ = fmt.Fprintln(w, s)
}

// errorWriter keeps the first error so every render helper can use one writer.
type errorWriter struct {
	writer io.Writer
	err    error
}

func (w *errorWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, err
}

// escapeTitle treats titles as plain text while retaining readable headings.
func escapeTitle(title string) string {
	s := mdfence.HTMLText(title)
	return strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "#", "\\#").Replace(s)
}
