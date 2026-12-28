package linter

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// ErrUnknownRule is returned (wrapped) when a name matches no rule, category
// or pattern.
var ErrUnknownRule = errors.New("unknown rule, category or pattern")

// Registry manages a collection of lint rules with enable/disable controls.
type Registry struct {
	// rules maps rule names to their definitions
	rules map[string]*Rule

	// enabled tracks which rules are currently enabled
	enabled map[string]bool

	// configs holds per-rule configuration
	configs map[string]RuleConfig

	// categories maps category names to rule names
	categories map[string][]string
}

// NewRegistry creates a new empty registry.
func NewRegistry() *Registry {
	return &Registry{
		rules:      make(map[string]*Rule),
		enabled:    make(map[string]bool),
		configs:    make(map[string]RuleConfig),
		categories: make(map[string][]string),
	}
}

// Register adds rules to the registry and validates them.
// Returns an error if any rule has an invalid name or duplicates an existing rule.
func (r *Registry) Register(rules ...*Rule) error {
	for _, rule := range rules {
		if rule.Name == "" {
			return fmt.Errorf("rule has empty name")
		}

		// Check for duplicate names
		if _, exists := r.rules[rule.Name]; exists {
			return fmt.Errorf("duplicate rule name: %s", rule.Name)
		}

		// Validate rule name format (kebab-case or snake_case)
		if !isValidRuleName(rule.Name) {
			return fmt.Errorf("invalid rule name %q: must be kebab-case or snake_case (lowercase with hyphens or underscores)", rule.Name)
		}

		// Register the rule
		r.rules[rule.Name] = rule

		// The zero value preserves the default-enabled behavior for custom rules.
		r.enabled[rule.Name] = !rule.DisabledByDefault && !rule.ExactEnable

		// Add to category index
		if rule.Category != "" {
			r.categories[rule.Category] = append(r.categories[rule.Category], rule.Name)
		}
	}

	return nil
}

// Rule returns the rule with the given name.
// Returns nil and false if the rule does not exist.
func (r *Registry) Rule(name string) (*Rule, bool) {
	rule, ok := r.rules[name]
	return rule, ok
}

// Enable enables the specified rules by name, category, glob pattern or "all".
// If a name matches both a rule and a category, the rule takes precedence.
// Every name that resolves is applied; names that match nothing are reported
// together in the returned error.
func (r *Registry) Enable(names ...string) error {
	return r.setEnabled(true, names)
}

// Disable disables the specified rules by name, category, glob pattern or
// "all", with the same resolution and error behaviour as Enable.
func (r *Registry) Disable(names ...string) error {
	return r.setEnabled(false, names)
}

// removedRules are the rules that buildtools dropped. Turning one off is no
// mistake, so that a config for an older version still works.
var removedRules = []string{"canonical-repository", "external-path"}

func (r *Registry) setEnabled(enabled bool, names []string) error {
	var unknown []string
	for _, name := range names {
		matched := r.resolve(name)
		// Turning off the rules of a project also works where there are none.
		if len(matched) == 0 && !enabled && (name == "policy" || name == CheckCategory || slices.Contains(removedRules, name)) {
			continue
		}
		if len(matched) == 0 && name != "all" {
			unknown = append(unknown, name)
			continue
		}
		for _, ruleName := range matched {
			if enabled && r.rules[ruleName].ExactEnable && (name != ruleName || name == "all") {
				continue
			}
			r.enabled[ruleName] = enabled
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("%w: %s", ErrUnknownRule, strings.Join(unknown, ", "))
	}
	return nil
}

// resolve returns the rule names selected by name: "all", an exact rule, a
// category, or a glob pattern, in that order of precedence.
func (r *Registry) resolve(name string) []string {
	// "*" alone also means the rules with a namespace, whose "/" a glob keeps.
	if name == "all" || name == "*" {
		return slices.Collect(maps.Keys(r.rules))
	}
	if _, exists := r.rules[name]; exists {
		return []string{name}
	}
	if rules, exists := r.categories[name]; exists {
		return rules
	}
	var matched []string
	if strings.Contains(name, "*") {
		for ruleName := range r.rules {
			if matchGlob(name, ruleName) {
				matched = append(matched, ruleName)
			}
		}
	}
	return matched
}

// SetConfig sets the configuration for a specific rule.
func (r *Registry) SetConfig(ruleName string, config RuleConfig) error {
	if _, exists := r.rules[ruleName]; !exists {
		return fmt.Errorf("unknown rule: %s", ruleName)
	}
	r.configs[ruleName] = config
	return nil
}

// GetConfig returns the configuration for a specific rule.
// Returns an empty config if none is set.
func (r *Registry) GetConfig(ruleName string) RuleConfig {
	if config, exists := r.configs[ruleName]; exists {
		return config
	}
	return RuleConfig{}
}

// EnabledRules returns all currently enabled rules in dependency order.
// Rules with no dependencies come first, followed by rules that depend on them.
// Returns an error if there is a dependency cycle among the enabled rules.
func (r *Registry) EnabledRules() ([]*Rule, error) {
	var enabled []*Rule
	for name, rule := range r.rules {
		if r.enabled[name] {
			enabled = append(enabled, rule)
		}
	}

	// Sort by dependencies using topological sort
	return topologicalSort(enabled)
}

// AllRules returns all registered rules.
func (r *Registry) AllRules() []*Rule {
	rules := make([]*Rule, 0, len(r.rules))
	for _, rule := range r.rules {
		rules = append(rules, rule)
	}

	// Sort by name for consistent ordering
	slices.SortFunc(rules, func(a, b *Rule) int { return cmp.Compare(a.Name, b.Name) })

	return rules
}

// Categories returns all known categories.
func (r *Registry) Categories() []string {
	cats := make([]string, 0, len(r.categories))
	for cat := range r.categories {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	return cats
}

// RulesByCategory returns all rules in a specific category.
func (r *Registry) RulesByCategory(category string) []*Rule {
	names, exists := r.categories[category]
	if !exists {
		return nil
	}

	rules := make([]*Rule, 0, len(names))
	for _, name := range names {
		if rule, exists := r.rules[name]; exists {
			rules = append(rules, rule)
		}
	}

	return rules
}

// Validate checks the registry for errors (cycles, missing dependencies).
func (r *Registry) Validate() error {
	// Check for cycles and missing dependencies
	for _, rule := range r.rules {
		if err := r.validateRule(rule, make(map[string]bool)); err != nil {
			return err
		}
	}
	return nil
}

// validateRule recursively checks a rule for dependency issues.
func (r *Registry) validateRule(rule *Rule, visited map[string]bool) error {
	// Check for cycles
	if visited[rule.Name] {
		return fmt.Errorf("dependency cycle detected involving rule: %s", rule.Name)
	}

	visited[rule.Name] = true
	defer delete(visited, rule.Name)

	// Check that all required rules exist
	for _, req := range rule.Requires {
		if _, exists := r.rules[req.Name]; !exists {
			return fmt.Errorf("rule %s requires unknown rule: %s", rule.Name, req.Name)
		}

		// Recursively validate dependencies
		if err := r.validateRule(req, visited); err != nil {
			return err
		}
	}

	return nil
}

// isValidRuleName checks if a rule name follows kebab-case or snake_case
// convention. A project's own rules have a namespace: "acme/test-size".
func isValidRuleName(name string) bool {
	namespace, rest, found := strings.Cut(name, "/")
	if found && !isValidNamePart(rest) {
		return false
	}
	return isValidNamePart(namespace)
}

// isValidNamePart allows lowercase letters, digits, hyphens, and underscores.
func isValidNamePart(name string) bool {
	if name == "" {
		return false
	}

	for i, ch := range name {
		if ch >= 'a' && ch <= 'z' {
			continue
		}
		if ch >= '0' && ch <= '9' && i > 0 {
			continue
		}
		if (ch == '-' || ch == '_') && i > 0 && i < len(name)-1 {
			continue
		}
		return false
	}

	return true
}

// matchGlob matches a string against a glob pattern using filepath.Match.
func matchGlob(pattern, str string) bool {
	matched, err := filepath.Match(pattern, str)
	// Treat malformed patterns as a non-match.
	return err == nil && matched
}

// topologicalSort sorts rules so dependencies come before dependents.
// Returns an error if a dependency cycle is detected.
func topologicalSort(rules []*Rule) ([]*Rule, error) {
	rules = slices.Clone(rules)
	slices.SortFunc(rules, func(a, b *Rule) int { return cmp.Compare(a.Name, b.Name) })
	// Build adjacency map and in-degree count
	deps := make(map[string][]*Rule)  // rule -> rules that depend on it
	inDegree := make(map[string]int)  // rule -> number of dependencies
	ruleMap := make(map[string]*Rule) // name -> rule

	for _, rule := range rules {
		ruleMap[rule.Name] = rule
	}

	for _, rule := range rules {
		if _, exists := inDegree[rule.Name]; !exists {
			inDegree[rule.Name] = 0
		}
		for _, req := range rule.Requires {
			// A requirement that is not part of the list being sorted
			// (e.g. disabled) imposes no ordering and is skipped; counting it
			// would leave the dependent with a permanent in-degree and
			// produce a bogus cycle error.
			if _, ok := ruleMap[req.Name]; !ok {
				continue
			}
			deps[req.Name] = append(deps[req.Name], rule)
			inDegree[rule.Name]++
		}
	}

	// Kahn's algorithm for topological sort
	var queue []*Rule
	for _, rule := range rules {
		if inDegree[rule.Name] == 0 {
			queue = append(queue, rule)
		}
	}

	var sorted []*Rule
	for len(queue) > 0 {
		rule := queue[0]
		queue = queue[1:]
		sorted = append(sorted, rule)

		for _, dependent := range deps[rule.Name] {
			inDegree[dependent.Name]--
			if inDegree[dependent.Name] == 0 {
				queue = append(queue, dependent)
			}
		}
	}

	// If we couldn't sort all rules, there's a cycle
	if len(sorted) != len(rules) {
		// Find which rules are involved in the cycle (those with non-zero in-degree)
		var cycleRules []string
		for name, degree := range inDegree {
			if degree > 0 {
				cycleRules = append(cycleRules, name)
			}
		}
		sort.Strings(cycleRules)
		return nil, fmt.Errorf("dependency cycle detected among rules: %v", cycleRules)
	}

	return sorted, nil
}
