// Package pathpattern matches project-relative path patterns.
package pathpattern

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// Pattern is a path pattern, split at "/". A part matches one part of a path as in
// path.Match. "**" matches any number of parts, and at least one at the end.
type Pattern []string

// Parse validates a slash-separated pattern relative to a configuration file.
func Parse(text string) (Pattern, error) {
	if strings.Contains(text, `\`) {
		return nil, fmt.Errorf(`pattern %q: use "/" between directories on every system`, text)
	}
	parts := strings.Split(strings.TrimSuffix(text, "/"), "/")
	for _, part := range parts {
		switch part {
		case "":
			return nil, fmt.Errorf("pattern %q: must be a path relative to the config file, without empty parts", text)
		case ".", "..":
			return nil, fmt.Errorf("pattern %q: %q is not allowed", text, part)
		case "**":
			continue
		}
		if strings.Contains(part, "**") {
			return nil, fmt.Errorf(`pattern %q: "**" must stand alone between slashes`, text)
		}
		if _, err := path.Match(part, ""); errors.Is(err, path.ErrBadPattern) {
			return nil, fmt.Errorf("pattern %q: %w", text, err)
		}
	}
	return parts, nil
}

// Match reports whether the pattern matches the path with these parts, or a
// directory above it. Its time is the product of the two lengths.
func (p Pattern) Match(parts []string) bool {
	// reached[i] says that the pattern so far matches the first i parts.
	reached := make([]bool, len(parts)+1)
	reached[0] = true
	for n, want := range p {
		next := make([]bool, len(parts)+1)
		if want == "**" {
			if n < len(p)-1 {
				copy(next, reached) // no part at all
			}
			for i := range parts {
				next[i+1] = next[i+1] || next[i] || reached[i]
			}
		} else {
			for i, part := range parts {
				ok, err := path.Match(want, part)
				next[i+1] = reached[i] && ok && err == nil
			}
		}
		reached = next
	}
	return slices.Contains(reached, true)
}

// ParseList validates an optional list of project path patterns. An omitted
// list is distinct from an empty one, which would silently disable a rule.
func ParseList(texts []string) ([]Pattern, error) {
	if texts == nil {
		return nil, nil
	}
	if len(texts) == 0 {
		return nil, errors.New("expected at least one path pattern")
	}
	out := make([]Pattern, len(texts))
	for i, text := range texts {
		hasDriveLetter := len(text) >= 2 &&
			text[1] == ':' &&
			(text[0] >= 'A' && text[0] <= 'Z' || text[0] >= 'a' && text[0] <= 'z')
		if hasDriveLetter {
			return nil, fmt.Errorf("pattern %q: expected a relative path without a drive letter", text)
		}
		p, err := Parse(text)
		if err != nil {
			return nil, err
		}
		out[i] = p
	}
	return out, nil
}
