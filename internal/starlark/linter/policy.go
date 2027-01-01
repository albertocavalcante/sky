package linter

import (
	"slices"
	"strings"
	"unicode"

	"github.com/albertocavalcante/sky/internal/skyconfig/pathpattern"
)

// Policy is a rule that a project states as data, so that no code of the project
// runs. It bans a call or a load, or requires arguments of a call.
type Policy struct {
	// ID is the rule name, as namespace/name.
	ID string
	// Message tells the reader what to do instead. It is optional for a
	// required argument.
	Message string
	// Call matches the written name of a called function, such as "genrule",
	// "native.*" or "*_test".
	Call string
	// AllowLoaded exempts the calls of a name that a load binds from a ban.
	AllowLoaded bool
	// Load is the module string of a banned load, as written.
	Load string
	// Symbols limits a banned load to these names of the module.
	Symbols []string
	// Args are the keyword arguments that each matching call must have.
	Args []string
	// Path patterns are relative to the configuration directory. Unscoped
	// rules also apply to files outside the project.
	Root                string
	Paths, ExcludePaths []pathpattern.Pattern
	// Severity replaces the default, a warning, if HasSeverity is set.
	Severity    Severity
	HasSeverity bool
}

// AppliesTo selects files before a policy inspects any calls or loads.
func (p Policy) AppliesTo(path string) bool {
	if len(p.Paths) == 0 && len(p.ExcludePaths) == 0 {
		return true
	}
	parts := pathpattern.Relative(p.Root, path)
	if len(parts) == 0 {
		return false
	}
	match := func(pattern pathpattern.Pattern) bool { return pattern.Match(parts) }
	return !slices.ContainsFunc(p.ExcludePaths, match) &&
		(len(p.Paths) == 0 || slices.ContainsFunc(p.Paths, match))
}

// CheckCategory is the category of every rule made from a check.
const CheckCategory = "check"

// Check declares a rule that a function of a Starlark file of the project
// implements. Running it runs that code.
type Check struct {
	// ID is the rule name, as namespace/name.
	ID string
	// File is the module of the function, relative to the directory of the
	// configuration, with slashes.
	File string
	// Function is the name of the function, which takes ctx and file.
	Function string
	// Doc describes the rule.
	Doc string
	// Severity replaces the default, a warning, if HasSeverity is set.
	Severity    Severity
	HasSeverity bool
}

// Description supplies the same text whether a project check runs or is
// listed without executing the project.
func (c Check) Description() string {
	if doc := InertLine(c.Doc); doc != "" {
		return doc
	}
	return InertLine("Project check " + c.Function + " in " + c.File + ".")
}

// GitHub Actions and Azure Pipelines recognize these anywhere on a line.
var commands = strings.NewReplacer("##[", "## [", "##vso[", "## vso[")

// InertLine prepares a description or finding for display on a single line.
func InertLine(text string) string {
	return protectLine(strings.Join(strings.Fields(visible(text, true)), " "))
}

// InertText preserves check output across multiple lines. Protect each line
// because a CI runner can trim indentation before reading a command.
func InertText(text string) string {
	lines := strings.Split(visible(text, false), "\n")
	for i, line := range lines {
		lines[i] = protectLine(line)
	}
	return strings.Join(lines, "\n")
}

func visible(text string, singleLine bool) string {
	return commands.Replace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || (singleLine && unicode.IsSpace(r)) {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text))
}

func protectLine(line string) string {
	if strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "::") {
		return "| " + line
	}
	return line
}
