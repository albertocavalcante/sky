package skyconfig

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

// LoadTOMLConfig loads a configuration from a TOML file.
func LoadTOMLConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config file %s: %w", path, err)
	}

	var cfg Config
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, fmt.Errorf("parsing TOML config %s: %w", path, err)
	}

	// An unknown key is almost always a typo of a real one (fail_unde for
	// fail_under) and would silently disable what the user meant to configure.
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, unknownKeysError(path, keys, knownKeyPaths())
	}

	if err := ValidateCoverageThreshold(cfg.Test.Coverage.FailUnder); err != nil {
		return nil, fmt.Errorf("config %s: test.coverage.fail_under: %w", path, err)
	}

	return &cfg, nil
}
