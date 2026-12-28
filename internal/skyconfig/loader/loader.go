// Package loader reads sky configurations of every format. It links the Starlark
// interpreter and runs config.sky and sky.star, so a program that must not
// execute project files uses skyconfig.LoadStaticConfig instead.
package loader

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	return loadConfigContext(context.Background(), path, timeout)
}

func loadConfigContext(ctx context.Context, path string, timeout time.Duration) (*skyconfig.Config, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, err := skyconfig.LoadStaticConfig(path)
	if errors.Is(err, skyconfig.ErrStarlarkConfig) {
		return loadStarlarkConfigContext(ctx, path, timeout)
	}
	if err == nil {
		err = ctx.Err()
	}
	return cfg, err
}

// DiscoverConfig loads the file that skyconfig.FindConfig selects for startDir.
// If no config is found, it returns the defaults and an empty path.
func DiscoverConfig(startDir string) (*skyconfig.Config, string, error) {
	return DiscoverConfigWithTimeout(startDir, DefaultStarlarkTimeout)
}

// DiscoverConfigWithTimeout discovers and loads a config with an execution limit.
func DiscoverConfigWithTimeout(startDir string, timeout time.Duration) (*skyconfig.Config, string, error) {
	return discoverConfig(context.Background(), startDir, timeout, false)
}

// DiscoverConfigContext supports cancellation and resolves a relative
// SKY_CONFIG from startDir. Legacy discovery retains process-relative behavior.
func DiscoverConfigContext(ctx context.Context, startDir string) (*skyconfig.Config, string, error) {
	return discoverConfig(ctx, startDir, DefaultStarlarkTimeout, true)
}

func discoverConfig(ctx context.Context, startDir string, timeout time.Duration, relativeToStart bool) (*skyconfig.Config, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	path, err := skyconfig.FindConfig(startDir)
	if err != nil {
		return nil, "", err
	}
	if path == "" {
		return skyconfig.DefaultConfig(), "", nil
	}
	if relativeToStart && !filepath.IsAbs(path) && startDir != "" {
		path = filepath.Join(startDir, path)
	}
	cfg, err := loadConfigContext(ctx, path, timeout)
	if err != nil {
		if os.Getenv(skyconfig.EnvConfig) != "" {
			err = fmt.Errorf("loading config from %s: %w", skyconfig.EnvConfig, err)
		}
		return nil, "", err
	}
	return cfg, path, nil
}
