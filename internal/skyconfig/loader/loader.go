// Package loader reads sky configurations of every format. It links the Starlark
// interpreter and runs config.sky and sky.star, so a program that must not
// execute project files uses skyconfig.LoadStaticConfig instead.
package loader

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/albertocavalcante/sky/internal/skyconfig"
)

// LoadConfig loads configuration from the specified path.
// The format is auto-detected based on file extension.
// Returns an error if the file doesn't exist or cannot be parsed.
func LoadConfig(path string) (*skyconfig.Config, error) {
	return LoadConfigWithTimeout(path, DefaultStarlarkTimeout)
}

// LoadConfigWithTimeout loads a config using the given Starlark execution limit.
func LoadConfigWithTimeout(path string, timeout time.Duration) (*skyconfig.Config, error) {
	cfg, err := skyconfig.LoadStaticConfig(path)
	if errors.Is(err, skyconfig.ErrStarlarkConfig) {
		return LoadStarlarkConfig(path, timeout)
	}
	return cfg, err
}

// DiscoverConfig loads the file that skyconfig.FindConfig selects for startDir.
// Returns the loaded config, the path to the config file, and any error.
// If no config is found, returns (skyconfig.DefaultConfig(), "", nil).
func DiscoverConfig(startDir string) (*skyconfig.Config, string, error) {
	return DiscoverConfigWithTimeout(startDir, DefaultStarlarkTimeout)
}

// DiscoverConfigWithTimeout discovers and loads a config with an execution limit.
func DiscoverConfigWithTimeout(startDir string, timeout time.Duration) (*skyconfig.Config, string, error) {
	path, err := skyconfig.FindConfig(startDir)
	if err != nil {
		return nil, "", err
	}
	if path == "" {
		return skyconfig.DefaultConfig(), "", nil
	}
	cfg, err := LoadConfigWithTimeout(path, timeout)
	if err != nil {
		if os.Getenv(skyconfig.EnvConfig) != "" {
			err = fmt.Errorf("loading config from %s: %w", skyconfig.EnvConfig, err)
		}
		return nil, "", err
	}
	return cfg, path, nil
}
