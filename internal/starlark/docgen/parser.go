package docgen

import (
	"cmp"
	"maps"
	"strings"
)

// ParsedDocstring represents a parsed docstring with sections.
type ParsedDocstring struct {
	// Summary is the first paragraph (short description).
	Summary string

	// Description is the full description (after summary, before sections).
	Description string

	// Args maps parameter names to their descriptions.
	Args map[string]string

	// ArgTypes maps the parameters written as "name (type):" to that type. It may
	// end in ", optional".
	ArgTypes map[string]string `json:"-"`

	// ArgsText is free text in the Args section that is not a "name:" entry
	// (lines before the first entry), joined by newlines; blank lines between
	// paragraphs are kept.
	ArgsText string

	// Returns is the return value description.
	Returns string

	// Yields is the yielded value description.
	Yields string

	// Raises maps exception types to their descriptions.
	Raises map[string]string

	// RaisesText is free text in the Raises section that is not a "type:"
	// entry, joined by newlines.
	RaisesText string

	// Example contains example code.
	Example string

	// Note contains additional notes.
	Note string

	// Warning contains warnings.
	Warning string

	// Todo contains TODO items.
	Todo string

	// SeeAlso contains references to related symbols.
	SeeAlso string

	// Deprecated contains a deprecation notice.
	Deprecated string
}

var sectionRegex = pattern(`^(Args|Arguments|Parameters|Keyword Args|Keyword Arguments|Other Parameters|Optional Args|Returns?|Yields?|Raises|Throws|Examples?|Notes?|See Also|Deprecated|Warning|Todo):`)

// ParseDocstring parses a docstring into structured sections.
func ParseDocstring(docstring string) *ParsedDocstring {
	parsed := &ParsedDocstring{
		Args:     make(map[string]string),
		ArgTypes: make(map[string]string),
		Raises:   make(map[string]string),
	}

	if docstring == "" {
		return parsed
	}

	// Normalize line endings
	docstring = strings.ReplaceAll(docstring, "\r\n", "\n")

	// Split into sections
	sections := splitSections(docstring)

	// Sections are applied in document order, so when a docstring has several
	// headers that map to the same field (Note:/Notes:, Args:/Arguments:/
	// Parameters:, ...) or repeats one, the last one wins. This must not depend
	// on map iteration order. The extra argument sections (Keyword Args:, ...)
	// all add to Args instead.
	extraArgs, extraTypes := make(map[string]string), make(map[string]string)
	var extraText []string
	for _, sec := range sections {
		header := strings.ToLower(strings.TrimSuffix(sec.header, ":"))
		content := sec.content

		switch header {
		case "":
			// Main description
			parts := splitSummaryDescription(strings.TrimSpace(content))
			parsed.Summary = parts[0]
			if len(parts) > 1 {
				parsed.Description = parts[1]
			}

		case trailingProse:
			if parsed.Description != "" {
				parsed.Description += "\n\n"
			}
			parsed.Description += content

		case "args", "arguments", "parameters":
			// Don't TrimSpace - parseArgsSection needs indentation to detect arg boundaries
			parsed.Args, parsed.ArgTypes, parsed.ArgsText = parseEntries(content)

		case "keyword args", "keyword arguments", "other parameters", "optional args":
			args, types, text := parseEntries(content)
			maps.Copy(extraArgs, args)
			maps.Copy(extraTypes, types)
			if text != "" {
				extraText = append(extraText, text)
			}

		case "returns", "return":
			parsed.Returns = dedentDocstring(content)

		case "yield", "yields":
			parsed.Yields = dedentDocstring(content)

		case "raises", "throws":
			// Don't TrimSpace - parseArgsSection needs indentation to detect arg boundaries
			parsed.Raises, _, parsed.RaisesText = parseEntries(content)

		case "example", "examples":
			parsed.Example = dedentDocstring(content)

		case "note", "notes":
			parsed.Note = dedentDocstring(content)

		case "warning":
			parsed.Warning = dedentDocstring(content)

		case "todo":
			parsed.Todo = dedentDocstring(content)

		case "see also":
			parsed.SeeAlso = dedentDocstring(content)

		case "deprecated":
			parsed.Deprecated = dedentDocstring(content)
		}
	}

	// A name described in the Args section keeps that description.
	for name, desc := range extraArgs {
		if parsed.Args[name] == "" {
			parsed.Args[name] = desc
		}
	}
	for name, typ := range extraTypes {
		if parsed.ArgTypes[name] == "" {
			parsed.ArgTypes[name] = typ
		}
	}
	if parsed.ArgsText != "" {
		extraText = append([]string{parsed.ArgsText}, extraText...)
	}
	parsed.ArgsText = strings.Join(extraText, "\n\n")

	return parsed
}

// docSection is one header/content pair of a docstring.
type docSection struct {
	header  string
	content string
}

// splitSections splits a docstring into sections based on headers.
// Sections are returned in document order; the description has header "".
// A section whose content is indented ends at the first line with no
// indentation; that prose is returned as a further description section.
// A section written at the header's own indentation runs to the next header.
func splitSections(docstring string) []docSection {
	// boundary is where a section, or the prose after one, begins.
	type boundary struct {
		start, content int
		header         string
	}
	const (
		unknown = iota // no content line seen yet
		indented
		unindented
	)

	// Only unindented headers outside fenced blocks start a section.
	var bounds []boundary
	offset := 0
	fence := ""     // open unindented or barely indented fence
	codeFence := "" // open fence inside an indented section
	inSection := false
	style := unknown
	for _, line := range strings.SplitAfter(docstring, "\n") {
		start := offset
		offset += len(line)
		text := strings.TrimSuffix(line, "\n")
		if fence != "" {
			if fenceClose(text, fence) {
				fence = ""
			}
			continue
		}
		if match := sectionRegex().FindString(text); match != "" {
			bounds = append(bounds, boundary{start, start + len(match), match})
			inSection, style, codeFence = true, unknown, ""
			continue
		}
		if inSection && strings.TrimSpace(text) != "" {
			code := strings.TrimLeft(text, " \t")
			isIndented := len(code) < len(text)
			switch {
			case codeFence != "":
				// Code may be flush left; it does not end the section.
				if fenceClose(code, codeFence) {
					codeFence = ""
				}
				continue
			case style == unknown && isIndented:
				style = indented
			case style == unknown:
				style = unindented
			case style == indented && !isIndented:
				bounds = append(bounds, boundary{start: start, content: start})
				inSection = false
			}
			// Deeper fences are invisible to fenceOpen(text) below.
			if style == indented && isIndented && fenceOpen(text) == "" {
				codeFence = fenceOpen(code)
			}
		}
		fence = fenceOpen(text)
	}

	if len(bounds) == 0 {
		// No sections, entire string is description
		return []docSection{{header: "", content: docstring}}
	}

	// Extract content before first section
	var sections []docSection
	if bounds[0].start > 0 {
		sections = append(sections, docSection{header: "", content: strings.TrimSpace(docstring[:bounds[0].start])})
	}

	// Extract each section
	for i, b := range bounds {
		contentEnd := len(docstring)
		if i+1 < len(bounds) {
			contentEnd = bounds[i+1].start
		}
		// Only trim trailing whitespace, preserve leading newlines and indentation
		content := strings.TrimRight(docstring[b.content:contentEnd], " \t\n\r")
		sections = append(sections, docSection{header: cmp.Or(b.header, trailingProse), content: content})
	}

	return sections
}

// trailingProse marks description text that follows a section.
const trailingProse = "prose"

// splitSummaryDescription splits text into summary (first paragraph) and description (rest).
func splitSummaryDescription(text string) []string {
	// Find first blank line
	parts := strings.SplitN(text, "\n\n", 2)
	if len(parts) == 1 {
		return []string{strings.TrimSpace(parts[0])}
	}
	return []string{
		strings.TrimSpace(parts[0]),
		strings.TrimSpace(parts[1]),
	}
}

// parseArgsSection parses an Args: section into name->description map.
func parseArgsSection(content string) map[string]string {
	args, _, _ := parseEntries(content)
	return args
}

// parseEntries parses an Args:/Raises: section into the descriptions and the
// types by name, and the free text that precedes the first entry.
func parseEntries(content string) (args, types map[string]string, _ string) {
	args, types = make(map[string]string), make(map[string]string)
	var text []string

	lines := strings.Split(content, "\n")
	var currentArg, inline string
	var more []string // the lines of the entry after its first
	baseIndent := -1
	save := func() {
		if currentArg != "" {
			args[currentArg] = entryText(inline, more)
		}
	}

	fenceEnd := -1 // the line that closes the fence of the current entry
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if i <= fenceEnd {
			more = append(more, line)
			continue
		}
		if trimmed == "" {
			// A blank line inside the leading free text separates paragraphs.
			if currentArg == "" && len(text) > 0 {
				text = append(text, "")
			}
			more = append(more, "")
			continue
		}

		indent := indentation(line)
		// Establish base indentation from first non-empty line
		if baseIndent < 0 {
			baseIndent = indent
		}

		// Check if this is a new argument definition
		// A new arg starts at base indentation level and has "name:" pattern
		colonIdx := strings.Index(trimmed, ":")
		switch {
		case indent <= baseIndent && colonIdx > 0:
			save()
			var typ string
			currentArg, typ = splitArgKey(strings.TrimSpace(trimmed[:colonIdx]))
			if typ != "" {
				types[currentArg] = typ
			}
			inline, more = strings.TrimSpace(trimmed[colonIdx+1:]), nil
			fenceEnd = closingLine(lines, i, inline, baseIndent)
		case currentArg != "":
			more = append(more, line)
			fenceEnd = closingLine(lines, i, trimmed, baseIndent)
		default:
			// Free text before the first entry.
			text = append(text, trimmed)
		}
	}
	save()

	return args, types, strings.TrimRight(strings.Join(text, "\n"), "\n")
}

// closingLine returns the line that closes the fence that text, on line i,
// opens. Up to there a line with a colon starts no entry, even if it is not
// indented. It returns -1 if a line that would start one, at the indentation of
// the names, comes first: a fence that was never closed must not take the next
// entry, whose own fence would look like its end.
func closingLine(lines []string, i int, text string, baseIndent int) int {
	fence := fenceOpen(text)
	if fence == "" {
		return -1
	}
	for j := i + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(lines[j])
		if fenceClose(trimmed, fence) {
			return j
		}
		if indentation(lines[j]) <= baseIndent && strings.Index(trimmed, ":") > 0 {
			break
		}
	}
	return -1
}

// indentation is the width of the spaces and tabs in front of a line.
func indentation(line string) int {
	width := 0
	for _, c := range line {
		switch c {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
			return width
		}
	}
	return width
}

// entryText is the description of an entry: the text after its colon and the
// lines below, which keep their indentation relative to each other.
func entryText(inline string, more []string) string {
	var prefix string // the indentation that the lines share
	first := true
	for _, line := range more {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if first {
			prefix, first = indent, false
		}
		for !strings.HasPrefix(indent, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	lines := []string{inline}
	for _, line := range more {
		lines = append(lines, strings.TrimRight(strings.TrimPrefix(line, prefix), " \t"))
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// splitArgKey splits the Google-style "name (type)" form of an argument key. Any
// other key is a name without a type.
func splitArgKey(key string) (name, typ string) {
	name, typ, ok := strings.Cut(key, "(")
	typ, closed := strings.CutSuffix(typ, ")")
	name = strings.TrimSpace(name)
	bare := strings.TrimPrefix(strings.TrimPrefix(name, "*"), "*")
	if !ok || !closed || !isIdentifier(bare) {
		return key, ""
	}
	return name, strings.TrimSpace(typ)
}

func isIdentifier(s string) bool {
	for i, r := range s {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return s != ""
}

// HasDocumentation returns true if the parsed docstring has meaningful content.
func (p *ParsedDocstring) HasDocumentation() bool {
	if p == nil {
		return false
	}
	return p.Summary != "" || p.Description != "" || p.ArgsText != "" || len(p.Args) > 0 ||
		p.Returns != "" || p.Yields != "" || p.RaisesText != "" || len(p.Raises) > 0 || p.Example != "" ||
		p.Note != "" || p.Warning != "" || p.Todo != "" || p.SeeAlso != "" || p.Deprecated != ""
}
