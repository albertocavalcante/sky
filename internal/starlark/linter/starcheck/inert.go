package starcheck

import (
	"errors"
	"strings"
	"unicode"
)

// The checks may be the code of a stranger, so what they say reaches a terminal
// or a CI log only as text.

// GitHub Actions and Azure Pipelines read these as commands anywhere in a line.
var commands = strings.NewReplacer("##[", "## [", "##vso[", "## vso[")

// visible is text without the characters that a terminal would obey, or that
// show it in another order, and without commands of a CI service.
func visible(text string) string {
	return commands.Replace(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && hidden(r) {
			return -1
		}
		return r
	}, text))
}

// hidden reports whether a character changes how the text around it is shown.
func hidden(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

// printed is what a check prints, each line after its name. GitHub Actions
// takes a line that starts with "::" as a command.
func printed(name, text string) string {
	lines := strings.Split(visible(text), "\n")
	for i, line := range lines {
		lines[i] = visible(name) + ": " + line
	}
	return strings.Join(lines, "\n")
}

// inert is the error, or one with its text and no command of a CI service. An
// error that has nothing to change keeps what it wraps.
func inert(err error) error {
	if err == nil {
		return nil
	}
	lines := strings.Split(visible(err.Error()), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "::") {
			lines[i] = "| " + line
		}
	}
	if safe := strings.Join(lines, "\n"); safe != err.Error() {
		return errors.New(safe)
	}
	return err
}
