package docgen

import (
	"regexp"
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

var sectionRegex = regexp.MustCompile(`^(Args|Arguments|Parameters|Returns?|Yields?|Raises|Throws|Examples?|Notes?|See Also|Deprecated|Warning|Todo):`)

// ParseDocstring parses a docstring into structured sections.
func ParseDocstring(docstring string) *ParsedDocstring {
	parsed := &ParsedDocstring{
		Args:   make(map[string]string),
		Raises: make(map[string]string),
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
	// on map iteration order.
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

		case "args", "arguments", "parameters":
			// Don't TrimSpace - parseArgsSection needs indentation to detect arg boundaries
			parsed.Args, parsed.ArgsText = parseEntries(content)

		case "returns", "return":
			parsed.Returns = dedentDocstring(content)

		case "yield", "yields":
			parsed.Yields = dedentDocstring(content)

		case "raises", "throws":
			// Don't TrimSpace - parseArgsSection needs indentation to detect arg boundaries
			parsed.Raises, parsed.RaisesText = parseEntries(content)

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

	return parsed
}

// docSection is one header/content pair of a docstring.
type docSection struct {
	header  string
	content string
}

// splitSections splits a docstring into sections based on headers.
// Sections are returned in document order; the description has header "".
func splitSections(docstring string) []docSection {
	var sections []docSection

	// Only unindented headers outside fenced blocks start a section.
	var matches [][]int
	offset := 0
	fence := ""
	for _, line := range strings.SplitAfter(docstring, "\n") {
		text := strings.TrimSuffix(line, "\n")
		if fence != "" {
			if fenceClose(text, fence) {
				fence = ""
			}
		} else if opening := fenceOpen(text); opening != "" {
			fence = opening
		} else if match := sectionRegex.FindStringIndex(text); match != nil {
			matches = append(matches, []int{offset + match[0], offset + match[1]})
		}
		offset += len(line)
	}

	if len(matches) == 0 {
		// No sections, entire string is description
		return append(sections, docSection{header: "", content: docstring})
	}

	// Extract content before first section
	if matches[0][0] > 0 {
		sections = append(sections, docSection{header: "", content: strings.TrimSpace(docstring[:matches[0][0]])})
	}

	// Extract each section
	for i, match := range matches {
		// Find the header ending at the first colon.
		headerEnd := strings.Index(docstring[match[0]:], ":")
		if headerEnd == -1 {
			continue
		}
		header := strings.TrimSpace(docstring[match[0] : match[0]+headerEnd+1])

		// Find content end (next section or end of string)
		contentStart := match[0] + headerEnd + 1
		var contentEnd int
		if i+1 < len(matches) {
			contentEnd = matches[i+1][0]
		} else {
			contentEnd = len(docstring)
		}

		content := docstring[contentStart:contentEnd]
		// Only trim trailing whitespace, preserve leading newlines and indentation
		content = strings.TrimRight(content, " \t\n\r")
		sections = append(sections, docSection{header: header, content: content})
	}

	return sections
}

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
	args, _ := parseEntries(content)
	return args
}

// parseEntries parses an Args:/Raises: section into a name->description map
// and the free text that precedes the first entry.
func parseEntries(content string) (map[string]string, string) {
	args := make(map[string]string)
	var text []string

	lines := strings.Split(content, "\n")
	var currentArg string
	var currentDesc strings.Builder
	baseIndent := -1

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			// A blank line inside the leading free text separates paragraphs.
			if currentArg == "" && len(text) > 0 {
				text = append(text, "")
			}
			continue
		}

		// Calculate indentation of this line
		indent := 0
		for _, ch := range line {
			if ch == ' ' {
				indent++
			} else if ch == '\t' {
				indent += 4
			} else {
				break
			}
		}

		trimmed := strings.TrimSpace(line)

		// Establish base indentation from first non-empty line
		if baseIndent < 0 {
			baseIndent = indent
		}

		// Check if this is a new argument definition
		// A new arg starts at base indentation level and has "name:" pattern
		colonIdx := strings.Index(trimmed, ":")
		if indent <= baseIndent && colonIdx > 0 {
			// Save previous arg
			if currentArg != "" {
				args[currentArg] = strings.TrimSpace(currentDesc.String())
			}

			// Parse new arg
			currentArg = argNameFromKey(strings.TrimSpace(trimmed[:colonIdx]))
			currentDesc.Reset()
			if colonIdx+1 < len(trimmed) {
				currentDesc.WriteString(strings.TrimSpace(trimmed[colonIdx+1:]))
			}
		} else if currentArg != "" {
			// Continuation of current arg description
			if currentDesc.Len() > 0 {
				currentDesc.WriteString(" ")
			}
			currentDesc.WriteString(trimmed)
		} else {
			// Free text before the first entry.
			text = append(text, trimmed)
		}
	}

	// Save last arg
	if currentArg != "" {
		args[currentArg] = strings.TrimSpace(currentDesc.String())
	}

	return args, strings.TrimRight(strings.Join(text, "\n"), "\n")
}

// typedArgRegex matches the Google-style "name (type)" form.
var typedArgRegex = regexp.MustCompile(`^(\*{0,2}[A-Za-z_][A-Za-z0-9_]*)\s*\(.*\)$`)

// argNameFromKey strips an optional "(type)" suffix from an argument key.
func argNameFromKey(key string) string {
	if m := typedArgRegex.FindStringSubmatch(key); m != nil {
		return m[1]
	}
	return key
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
