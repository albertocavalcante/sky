package skyconfig

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// LintBan forbids a call or a load. It is data: applying it runs no code.
type LintBan struct {
	// ID is the rule name, as namespace/name.
	ID string `json:"id" toml:"id"`
	// Call matches the written name of a called function, such as "genrule" or
	// "native.*", unless the file binds that name itself.
	Call string `json:"call" toml:"call"`
	// Load is the module string of a load, as written.
	Load string `json:"load" toml:"load"`
	// Symbols limits a banned load to these names of the module.
	Symbols []string `json:"symbols" toml:"symbols"`
	// Message tells the reader what to do instead.
	Message string `json:"message" toml:"message"`
	// Severity is error, warning (the default), info or hint.
	Severity string `json:"severity" toml:"severity"`
}

// LintRequirement says that each matching call passes some keyword arguments.
type LintRequirement struct {
	ID       string   `json:"id" toml:"id"`
	Call     string   `json:"call" toml:"call"`
	Args     []string `json:"args" toml:"args"`
	Message  string   `json:"message" toml:"message"`
	Severity string   `json:"severity" toml:"severity"`
}

// ErrInvalidPolicy is wrapped by the error of ValidatePolicies.
var ErrInvalidPolicy = errors.New("invalid lint ban or requirement")

var (
	identifier  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	callPattern = regexp.MustCompile(`^[A-Za-z_*?][A-Za-z0-9_*?]*(\.[A-Za-z_*?][A-Za-z0-9_*?]*)*$`)
)

var policyID = regexp.MustCompile(`^[a-z]([a-z0-9_-]*[a-z0-9])?/[a-z]([a-z0-9_-]*[a-z0-9])?$`)

// ValidatePolicies reports every ban and requirement that could not be applied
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
		case !policyID.MatchString(id):
			problem(`id must be namespace/name in lowercase, such as "acme/no-genrule"`)
		case seen[id]:
			problem("another ban or requirement has this id")
		}
		seen[id] = true
		switch {
		case call == "load":
			problem(`a load is not a call; use load = "<module>"`)
		case call != "" && !callPattern.MatchString(call):
			problem(`call must be a name or a dotted name, with * as a wildcard`)
		}
		if severity != "" && !slices.Contains([]string{"error", "warning", "info", "hint"}, severity) {
			problem("severity must be error, warning, info or hint")
		}
		return problem
	}
	for i, ban := range c.Bans {
		problem := check("ban", i, ban.ID, ban.Call, ban.Severity)
		if (ban.Call == "") == (ban.Load == "") {
			problem("set exactly one of call and load")
		}
		if len(ban.Symbols) > 0 && ban.Load == "" {
			problem("symbols needs load")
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
		if requirement.Call == "" {
			problem("call is required")
		}
		if len(requirement.Args) == 0 || slices.ContainsFunc(requirement.Args, notIdentifier) {
			problem("args needs the names of the required arguments")
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalidPolicy, errors.Join(problems...))
}

func notIdentifier(name string) bool { return !identifier.MatchString(name) }
