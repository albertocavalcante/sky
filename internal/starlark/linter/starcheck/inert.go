package starcheck

import (
	"strings"
	"unicode"
)

// The checks may be the code of a stranger, so what they say reaches a terminal
// or a CI log only as text.

// visible is text without the characters that a terminal would obey, or that
// show it in another order.
func visible(text string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return -1
		}
		return r
	}, text)
}

// printed is what a check prints, each line after its name. A CI service takes
// a line that starts with "::" as a command.
func printed(name, text string) string {
	lines := strings.Split(visible(text), "\n")
	for i, line := range lines {
		lines[i] = visible(name) + ": " + line
	}
	return strings.Join(lines, "\n")
}

// failure is the text of an error with no line that a CI service would take as a
// command.
func failure(text string) string {
	lines := strings.Split(visible(text), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "::") {
			lines[i] = "| " + line
		}
	}
	return strings.Join(lines, "\n")
}
