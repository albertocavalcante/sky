package skyconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/skyconfig/pathpattern"
)

// LintBan forbids a call or a load. It is data: applying it runs no code.
type LintBan struct {
	// ID is the rule name, as namespace/name.
	ID string `json:"id" toml:"id"`
	// Call matches the written name of a called function, such as "genrule" or
	// "native.*", unless the file defines that name itself.
	Call string `json:"call" toml:"call"`
	// AllowLoaded leaves alone the calls of a name that a load binds. It is a
	// pointer so that writing it without Call is a mistake with any value.
	AllowLoaded *bool `json:"allow_loaded" toml:"allow_loaded"`
	// Load is the module string of a load, as written.
	Load string `json:"load" toml:"load"`
	// Symbols limits a banned load to these names of the module.
	Symbols []string `json:"symbols" toml:"symbols"`
	// Paths and ExcludePaths restrict the project-relative files the rule applies to.
	Paths        []string `json:"paths" toml:"paths"`
	ExcludePaths []string `json:"exclude_paths" toml:"exclude_paths"`
	// Message tells the reader what to do instead.
	Message string `json:"message" toml:"message"`
	// Severity is error, warning (the default), info or hint.
	Severity string `json:"severity" toml:"severity"`
}

// LintRequirement says that each matching call passes some keyword arguments.
type LintRequirement struct {
	ID           string   `json:"id" toml:"id"`
	Call         string   `json:"call" toml:"call"`
	Args         []string `json:"args" toml:"args"`
	Paths        []string `json:"paths" toml:"paths"`
	ExcludePaths []string `json:"exclude_paths" toml:"exclude_paths"`
	Message      string   `json:"message" toml:"message"`
	Severity     string   `json:"severity" toml:"severity"`
}

// LintCheck declares a rule that a function of a Starlark file implements.
// Unlike a ban, applying it runs code of the project.
type LintCheck struct {
	ID string `json:"id" toml:"id"`
	// File is relative to the directory of the configuration, with slashes.
	File     string `json:"file" toml:"file"`
	Function string `json:"function" toml:"function"`
	// Doc describes the rule.
	Doc      string `json:"doc" toml:"doc"`
	Severity string `json:"severity" toml:"severity"`
}

// These checks are written out: regexp would add a quarter of a megabyte to
// every command that reads a configuration.

// isPolicyID reports whether id is namespace/name, each in lowercase letters,
// digits, "-" and "_", from a letter to a letter or digit.
func isPolicyID(id string) bool {
	namespace, name, found := strings.Cut(id, "/")
	return found && isIDPart(namespace) && isIDPart(name)
}

func isIDPart(part string) bool {
	if part == "" || !isLower(part[0]) || strings.HasSuffix(part, "-") || strings.HasSuffix(part, "_") {
		return false
	}
	return consistsOf(part, func(c byte) bool { return isLower(c) || isDigit(c) || c == '-' || c == '_' })
}

// isCallPattern reports whether call is a name or a dotted name, in which "*"
// and "?" stand for other characters.
func isCallPattern(call string) bool {
	for part := range strings.SplitSeq(call, ".") {
		if part == "" || isDigit(part[0]) {
			return false
		}
		if !consistsOf(part, func(c byte) bool { return isNameByte(c) || c == '*' || c == '?' }) {
			return false
		}
	}
	return true
}

func notIdentifier(name string) bool {
	return name == "" || isDigit(name[0]) || !consistsOf(name, isNameByte)
}

func consistsOf(s string, allowed func(byte) bool) bool {
	for i := range len(s) {
		if !allowed(s[i]) {
			return false
		}
	}
	return true
}

func isLower(c byte) bool { return 'a' <= c && c <= 'z' }

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func isNameByte(c byte) bool { return isLower(c) || 'A' <= c && c <= 'Z' || isDigit(c) || c == '_' }

// severities are the values of every severity setting.
var severities = []string{"error", "warning", "info", "hint"}

// LintRule is the settings of one rule.
type LintRule struct {
	Severity string `json:"severity" toml:"severity"`
}

// ValidateRules checks the settings of single rules. The linter checks that the
// rules exist.
func (c LintConfig) ValidateRules() error {
	for _, name := range slices.Sorted(maps.Keys(c.Rules)) {
		if severity := c.Rules[name].Severity; !slices.Contains(severities, severity) {
			return fmt.Errorf(
				"lint.rules.%q: severity %q must be one of %s",
				name,
				severity,
				strings.Join(severities, ", "),
			)
		}
	}
	return nil
}

// ValidatePolicies reports every ban, requirement and check that could not be applied
// as written.
func (c LintConfig) ValidatePolicies() error {
	var problems []error
	seen := map[string]bool{}
	check := func(table string, index int, id, call, severity string) func(string, ...any) {
		where := fmt.Sprintf("lint.%s[%d]", table, index)
		if id != "" {
			where += " (" + id + ")"
		}
		problem := func(format string, args ...any) {
			problems = append(problems, fmt.Errorf("%s: "+format, append([]any{where}, args...)...))
		}
		switch {
		case !isPolicyID(id):
			problem(`id must be namespace/name in lowercase, such as "acme/no-genrule"`)
		case seen[id]:
			problem("another ban, requirement or check has this id")
		}
		seen[id] = true
		switch {
		case call == "load":
			problem(`a load is not a call; use load = "<module>"`)
		case call != "" && !isCallPattern(call):
			problem(`call must be a name or a dotted name, with * as a wildcard`)
		}
		if severity != "" && !slices.Contains(severities, severity) {
			problem("severity must be error, warning, info or hint")
		}
		return problem
	}
	validatePaths := func(problem func(string, ...any), paths, exclude []string) {
		for _, entry := range []struct {
			key      string
			patterns []string
		}{{"paths", paths}, {"exclude_paths", exclude}} {
			if _, err := pathpattern.ParseList(entry.patterns); err != nil {
				problem("%s: %v", entry.key, err)
			}
		}
	}
	for i, ban := range c.Bans {
		problem := check("ban", i, ban.ID, ban.Call, ban.Severity)
		validatePaths(problem, ban.Paths, ban.ExcludePaths)
		if (ban.Call == "") == (ban.Load == "") {
			problem("set exactly one of call and load")
		}
		if strings.Contains(ban.Load, "*") {
			problem("load has no wildcards: name one module, as written in the load")
		}
		if len(ban.Symbols) > 0 && ban.Load == "" {
			problem("symbols needs load")
		}
		if ban.AllowLoaded != nil && ban.Call == "" {
			problem("allow_loaded needs call")
		}
		if ban.Symbols != nil && len(ban.Symbols) == 0 {
			problem("symbols is empty; leave it out to ban the whole module")
		}
		if slices.ContainsFunc(ban.Symbols, notIdentifier) {
			problem("symbols must be names")
		}
		if strings.TrimSpace(ban.Message) == "" {
			problem("message is required: say what to do instead")
		}
	}
	for i, requirement := range c.Requirements {
		problem := check("require", i, requirement.ID, requirement.Call, requirement.Severity)
		validatePaths(problem, requirement.Paths, requirement.ExcludePaths)
		if requirement.Call == "" {
			problem("call is required")
		}
		if len(requirement.Args) == 0 || slices.ContainsFunc(requirement.Args, notIdentifier) {
			problem("args needs the names of the required arguments")
		}
	}
	for i, custom := range c.Checks {
		problem := check("check", i, custom.ID, "", custom.Severity)
		cleaned := path.Clean(custom.File)
		unsafeCheckPath := custom.File == "" ||
			cleaned == "." ||
			!fs.ValidPath(cleaned) ||
			strings.Contains(custom.File, `\`) ||
			hasDriveLetter(custom.File)
		if unsafeCheckPath {
			problem("file must be a path below the directory of the configuration, with slashes")
		}
		if notIdentifier(custom.Function) {
			problem("function needs the name of a function of the file")
		}
	}
	return errors.Join(problems...)
}

func hasDriveLetter(p string) bool {
	return len(p) >= 2 && p[1] == ':' && (p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z')
}
