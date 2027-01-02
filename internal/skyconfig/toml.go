package skyconfig

import (
	"fmt"
	"slices"

	"github.com/BurntSushi/toml"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// LoadTOMLConfig loads a configuration from a TOML file.
func LoadTOMLConfig(path string) (*Config, error) {
	data, err := filekind.ReadConfigFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config file %s: %w", path, err)
	}

	if err := checkNesting(string(data)); err != nil {
		return nil, fmt.Errorf("parsing TOML config %s: %w", path, err)
	}

	cfg := DefaultConfig()
	md, err := toml.Decode(string(data), cfg)
	if err != nil {
		return nil, fmt.Errorf("parsing TOML config %s: %w", path, err)
	}

	// An unknown key is almost always a typo of a real one (fail_unde for
	// fail_under) and would silently disable what the user meant to configure.
	// BurntSushi matches keys case-insensitively, so check the keys as written
	// against the exact-case key set instead of relying on Undecoded.
	known := KnownKeyPaths()
	var keys []string
	for _, k := range md.Keys() {
		keys = append(keys, k.String())
		// The decoder skips a map field whose value is not a table.
		if slices.Contains(known, k.String()+AnyKey) && md.Type(k...) != "Hash" {
			return nil, fmt.Errorf("config %s: %s must be a table", path, k)
		}
	}
	if unknown := unknownKeys(keys, known); len(unknown) > 0 {
		return nil, UnknownKeysError(path, unknown, known)
	}

	if err := ValidateCoverageThreshold(cfg.Test.Coverage.FailUnder); err != nil {
		return nil, fmt.Errorf("config %s: test.coverage.fail_under: %w", path, err)
	}

	// The names below lint.rules are free, so the check above did not look at
	// what follows them.
	for _, k := range md.Keys() {
		unknownRuleKey := len(k) > 3 &&
			k[0] == "lint" &&
			k[1] == "rules" &&
			(len(k) > 4 || k[3] != "severity")
		if unknownRuleKey {
			return nil, fmt.Errorf("config %s: unknown key %s: a rule has only severity", path, k)
		}
	}
	if err := cfg.Lint.ValidateRules(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}

	if err := cfg.Lint.ValidatePolicies(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}

	return cfg, nil
}
