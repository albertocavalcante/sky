package linter

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Config represents the skylint configuration file structure.
type Config struct {
	// Schema is an optional editor schema URL; it does not affect linting.
	Schema string `json:"$schema,omitempty"`
	// Enable is a list of rules or categories to enable (e.g., ["all"], ["correctness"])
	Enable []string `json:"enable,omitempty"`

	// Disable is a list of rules or patterns to disable (e.g., ["native-*"])
	Disable []string `json:"disable,omitempty"`

	// WarningsAsErrors treats all warnings as errors
	WarningsAsErrors bool `json:"warnings_as_errors,omitempty"`

	// Rules contains per-rule configuration overrides
	Rules map[string]RuleConfigOverride `json:"rules,omitempty"`

	// Policies are the project's own bans and required arguments. Only the
	// unified configuration has them.
	Policies []Policy `json:"-"`

	// Checks are the project's own rules in Starlark, whose files are below
	// ChecksDir. Only the unified configuration has them.
	Checks    []Check `json:"-"`
	ChecksDir string  `json:"-"`
}

// RuleConfigOverride allows overriding rule-specific settings.
type RuleConfigOverride struct {
	// Severity overrides the default severity for this rule
	Severity string `json:"severity,omitempty"`

	// Options contains rule-specific configuration options
	Options map[string]any `json:"options,omitempty"`
}

// LoadConfig loads the configuration file from the specified path.
// If path is empty, it searches for .skylint.json in the current directory and parent directories.
func LoadConfig(path string) (*Config, error) {
	return LoadConfigWith(path, filekind.ReadConfigFile)
}

// LoadConfigWith is LoadConfig with a function that reads the file. A command reads a
// path that the user typed with os.ReadFile, because it may well be a pipe.
func LoadConfigWith(path string, read func(string) ([]byte, error)) (*Config, error) {
	configPath := path

	// If no path specified, search for .skylint.json
	if configPath == "" {
		found, err := findConfigFile()
		if err != nil {
			return nil, fmt.Errorf("finding config file: %w", err)
		}
		if found == "" {
			// No config file found, return default config
			return &Config{}, nil
		}
		configPath = found
	}

	// Read the config file
	data, err := read(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("config file not found: %s", configPath)
		}
		return nil, fmt.Errorf("read config file: %w", err)
	}

	// Parse the JSON
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("parse config file: %w", err)
	}
	if err := checkUnknownKeys(data); err != nil {
		return nil, fmt.Errorf("config file %s: %w", configPath, err)
	}

	return &config, nil
}

// findConfigFile searches for .skylint.json in the current directory and parent directories.
// Returns an empty string if no config file is found.
func findConfigFile() (string, error) {
	// Start from current working directory
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}

	return FindConfigFile(dir)
}

// FindConfigFile searches upward from dir for a legacy JSON lint config.
func FindConfigFile(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve config search directory: %w", err)
	}
	// Search up the directory tree
	for {
		configPath := filepath.Join(dir, ".skylint.json")
		if _, err := os.Stat(configPath); err == nil {
			return configPath, nil
		}

		// Move to parent directory
		parent := filepath.Dir(dir)
		if parent == dir {
			// Reached the root directory
			break
		}
		dir = parent
	}

	return "", nil
}

// ApplyToRegistry applies the configuration to a registry. The two lists have
// no order between them, so "all" in either is applied first and the other
// names refine it. A name in both lists is disabled.
func (c *Config) ApplyToRegistry(registry *Registry) error {
	if slices.Contains(c.Enable, "all") {
		if err := registry.Enable("all"); err != nil {
			return fmt.Errorf("config enable: %w", err)
		}
	}
	if slices.Contains(c.Disable, "all") {
		if err := registry.Disable("all"); err != nil {
			return fmt.Errorf("config disable: %w", err)
		}
	}
	if err := registry.Enable(withoutAll(c.Enable)...); err != nil {
		return fmt.Errorf("config enable: %w", err)
	}
	if err := registry.Disable(withoutAll(c.Disable)...); err != nil {
		return fmt.Errorf("config disable: %w", err)
	}

	// Apply per-rule configuration
	for ruleName, override := range c.Rules {
		// Check if rule exists
		if _, exists := registry.Rule(ruleName); !exists {
			return fmt.Errorf("unknown rule in config: %s", ruleName)
		}

		// Parse severity override
		var severity Severity
		hasSeverity := override.Severity != ""
		if hasSeverity {
			sev, err := parseSeverity(override.Severity)
			if err != nil {
				return fmt.Errorf("invalid severity for rule %s: %w", ruleName, err)
			}
			severity = sev
		}

		// Set the config
		if err := registry.SetConfig(ruleName, RuleConfig{
			Severity:         severity,
			SeverityOverride: hasSeverity,
			Options:          override.Options,
		}); err != nil {
			return fmt.Errorf("setting config for rule %s: %w", ruleName, err)
		}
	}

	return nil
}

func withoutAll(names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == "all" })
}

// parseSeverity converts a string to a Severity value.
func parseSeverity(s string) (Severity, error) {
	switch s {
	case "error":
		return SeverityError, nil
	case "warning":
		return SeverityWarning, nil
	case "info":
		return SeverityInfo, nil
	case "hint":
		return SeverityHint, nil
	default:
		return 0, fmt.Errorf("unknown severity: %s (must be one of: error, warning, info, hint)", s)
	}
}

// checkUnknownKeys rejects keys that Config and RuleConfigOverride do not
// define, so a misspelled option fails loudly instead of doing nothing. data
// has already been unmarshalled successfully into a Config.
func checkUnknownKeys(data []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil // not an object; Unmarshal into Config already accepted it (null)
	}
	var problems []string
	if raw, ok := top["$schema"]; ok && string(raw) == "null" {
		problems = append(problems, `"$schema" must be a string`)
	}
	problems = append(problems, unknownKeys("", slices.Sorted(maps.Keys(top)), jsonKeys(reflect.TypeFor[Config]()))...)

	var rules map[string]map[string]json.RawMessage
	if raw, ok := top["rules"]; ok {
		_ = json.Unmarshal(raw, &rules) // shape already validated
	}
	known := jsonKeys(reflect.TypeFor[RuleConfigOverride]())
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		problems = append(problems, unknownKeys(fmt.Sprintf(" in rules.%s", name), slices.Sorted(maps.Keys(rules[name])), known)...)
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// unknownKeys describes each of keys that is not in known, with a hint for the
// closest known key when it is a near miss.
func unknownKeys(where string, keys, known []string) []string {
	var out []string
	for _, key := range keys {
		if slices.Contains(known, key) {
			continue
		}
		msg := fmt.Sprintf("unknown key %q%s", key, where)
		if best := closestKey(key, known); best != "" {
			msg += fmt.Sprintf(" (did you mean %q?)", best)
		}
		out = append(out, msg)
	}
	return out
}

// jsonKeys returns the JSON object keys of a struct type.
func jsonKeys(t reflect.Type) []string {
	var keys []string
	for f := range t.Fields() {
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	return keys
}

// closestKey returns the known key within a small edit distance of key, or "".
func closestKey(key string, known []string) string {
	best, bestDist := "", 3
	for _, k := range known {
		if d := editDistance(key, k); d < bestDist {
			best, bestDist = k, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance between a and b.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
