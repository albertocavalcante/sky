package starcheck

import (
	"errors"
	"strings"
	"unicode"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// hidden reports whether a character changes how the text around it is shown.
func hidden(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

// printed is what a check prints, each line after its name. GitHub Actions
// takes a line that starts with "::" as a command.
func printed(name, text string) string {
	lines := strings.Split(linter.InertText(text), "\n")
	for i, line := range lines {
		lines[i] = linter.InertText(name) + ": " + line
	}
	return strings.Join(lines, "\n")
}

// inert is the error, or one with its text and no command of a CI service. An
// error that has nothing to change keeps what it wraps.
func inert(err error) error {
	if err == nil {
		return nil
	}
	if safe := linter.InertText(err.Error()); safe != err.Error() {
		return errors.New(safe)
	}
	return err
}
