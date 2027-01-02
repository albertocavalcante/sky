// Package targetlabel reads the label of one target, as a user writes it on a
// command line. It refuses patterns, query expressions and flags. For the labels in
// load statements, see package resolver.
package targetlabel

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	digits  = "0123456789"
	letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

// Label names one target. Only Bazel and Buck2 make one, so its text is checked.
type Label struct {
	cell, pkg, name string
}

// Cell returns the Buck2 cell before "//", or "".
func (l Label) Cell() string { return l.cell }

// String returns the label as it was written.
func (l Label) String() string { return l.cell + "//" + l.pkg + ":" + l.name }

// Query returns the label as one word of the query language of Bazel and Buck2. It
// has quotes if a character, such as "+", could be an operator. Neither language has
// escapes (Bazel 9.4.0 query2/engine/Lexer.java, buck2 e4e56a44
// buck2_query_parser/src/lib.rs), so the parsers here refuse a double quote.
func (l Label) Query() string {
	text := l.String()
	if strings.Trim(text, letters+digits+"_./:-") == "" {
		return text
	}
	return `"` + text + `"`
}

// Bazel reads a label of the main repository in the form "//pkg:name". The characters are
// those of LabelValidator.java in Bazel 9.4.0, without the double quote. Bazel also takes
// "." as the last part of a name, for data directories. This does not.
func Bazel(text string) (Label, error) {
	label, err := split(text)
	if err != nil {
		return Label{}, err
	}
	if strings.HasPrefix(label.cell, "@") {
		return Label{}, fmt.Errorf("%q names a repository; write //pkg:name for a target of the main one", text)
	}
	if label.cell != "" {
		return Label{}, fmt.Errorf("%q is not a target label; write //pkg:name", text)
	}
	if err := checkBazel(text, label); err != nil {
		return Label{}, err
	}
	switch label.name {
	case "all", "all-targets", "*":
		return Label{}, fmt.Errorf("%q stands for all targets of a package; name one", text)
	}
	return label, nil
}

// BazelProvider checks a provider key, such as "//pkg:rules.bzl%Info".
func BazelProvider(text string) error {
	// A label can have a "%" too.
	i := strings.LastIndex(text, "%")
	if i < 0 || !isIdentifier(text[i+1:]) {
		return fmt.Errorf("%q names no provider; write //pkg:rules.bzl%%Info", text)
	}
	label, err := Bazel(text[:i])
	if err != nil {
		return fmt.Errorf("write a provider as //pkg:rules.bzl%%Info: %w", err)
	}
	if !strings.HasSuffix(label.name, ".bzl") {
		return fmt.Errorf("%q is not a provider of a .bzl file", text)
	}
	return nil
}

// Buck2 reads a label such as "//pkg:name" or "cell//pkg:name". The characters of a
// name are those of target/name.rs in buck2 e4e56a44, without the backslash. Buck2 takes
// more characters in a package than this, and names with empty, "." or ".." parts.
func Buck2(text string) (Label, error) {
	const name = letters + digits + `_,.=-/~@!+$`
	label, err := split(text)
	if err != nil {
		return Label{}, err
	}
	for _, part := range []struct{ what, text, chars string }{
		{"cell", label.cell, letters + digits + "_.-"},
		{"package", label.pkg, name},
		{"target name", label.name, name},
	} {
		for _, r := range part.text {
			if !strings.ContainsRune(part.chars, r) {
				return Label{}, fmt.Errorf("%q: %q is not allowed in a %s", text, r, part.what)
			}
		}
	}
	if strings.HasPrefix(label.cell, "-") {
		return Label{}, fmt.Errorf("%q is a flag, not a label", text)
	}
	return label, nil
}

// split checks what the labels of both hosts have in common.
func split(text string) (Label, error) {
	if !utf8.ValidString(text) {
		return Label{}, fmt.Errorf("%q is not valid UTF-8", text)
	}
	cell, rest, ok := strings.Cut(text, "//")
	if !ok || strings.Contains(cell, ":") {
		return Label{}, fmt.Errorf("%q is not a target label; write //pkg:name", text)
	}
	pkg, name, ok := strings.Cut(rest, ":")
	if !ok || name == "" || name == "..." {
		return Label{}, fmt.Errorf("%q does not name one target; write //pkg:name", text)
	}
	if pkg != "" {
		for part := range strings.SplitSeq(pkg, "/") {
			if strings.Trim(part, ".") == "" { // also the "..." of a pattern
				return Label{}, fmt.Errorf("%q: the package has an empty part or one of only dots", text)
			}
		}
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." {
			return Label{}, fmt.Errorf(`%q: the target name has an empty, "." or ".." part`, text)
		}
	}
	return Label{cell: cell, pkg: pkg, name: name}, nil
}

func checkBazel(text string, label Label) error {
	for _, r := range label.pkg + "/" + label.name {
		if r < ' ' || r == 0x7f || strings.ContainsRune(`:\`, r) {
			return fmt.Errorf("%q: %q is not allowed in a label", text, r)
		}
		if r == '"' {
			return errors.New(`a label with a double quote is not supported`)
		}
	}
	for _, r := range label.pkg {
		if r >= 0x80 {
			return fmt.Errorf("%q: %q is not allowed in a package", text, r)
		}
	}
	return nil
}

func isIdentifier(s string) bool {
	return s != "" && strings.Trim(s, letters+digits+"_") == "" && !strings.ContainsRune(digits, rune(s[0]))
}
