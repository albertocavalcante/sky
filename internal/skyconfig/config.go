// Package skyconfig provides unified configuration loading for sky tools.
//
// It supports two configuration formats:
//   - config.sky / sky.star: Dynamic Starlark configuration (dogfooding!)
//   - sky.toml: Simple, declarative TOML configuration
//
// The package provides automatic discovery of configuration files,
// walking up the directory tree from the current directory.
//
// Configuration can also be specified via:
//   - SKY_CONFIG environment variable
//   - --config flag on individual tools
//
// This package reads only TOML. Package loader also runs Starlark configs, and
// is separate so that skyls does not link the interpreter.
package skyconfig

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Config file names in priority order.
const (
	// ConfigSky is the canonical Starlark config filename.
	ConfigSky = "config.sky"
	// ConfigStarLegacy is the legacy Starlark config filename (also supported).
	ConfigStarLegacy = "sky.star"
	// ConfigTOML is the TOML config filename.
	ConfigTOML = "sky.toml"
)

// EnvConfig is the environment variable for specifying config file path.
const EnvConfig = "SKY_CONFIG"

// ErrConflict is returned when multiple config files exist in the same directory.
var ErrConflict = errors.New("multiple config files found in the same directory; use only one")

// Config represents the unified sky configuration.
type Config struct {
	// Check configures skycheck diagnostics.
	Check CheckConfig `json:"check" toml:"check"`

	// Test contains test runner configuration.
	Test TestConfig `json:"test" toml:"test"`

	// Lint contains linter configuration (future use).
	Lint LintConfig `json:"lint" toml:"lint"`

	// Dialect says which dialect the files use.
	Dialect DialectConfig `json:"dialect" toml:"dialect"`
}

// DialectConfig chooses the dialect of files whose name does not settle it. It
// holds the text of the file: package dialects/choice checks and applies it.
type DialectConfig struct {
	// Definitions are the paths of dialect files, relative to the directory of the
	// config file. Package dialects/dialectfile describes them.
	Definitions []string `json:"definitions" toml:"definitions"`

	// Default is the dialect of files that no rule matches.
	Default string `json:"default" toml:"default"`

	// Rules choose by path. The first one that matches wins.
	Rules []DialectRule `json:"rules" toml:"rules"`
}

// DialectRule gives the files at some paths a dialect.
type DialectRule struct {
	// Paths are patterns relative to the directory of the config file.
	Paths []string `json:"paths" toml:"paths"`

	// Use is the name of the dialect.
	Use string `json:"use" toml:"use"`
}

// CheckConfig controls skycheck diagnostic severity.
type CheckConfig struct {
	WarningsAsErrors bool          `json:"warnings_as_errors" toml:"warnings_as_errors"`
	Severity         CheckSeverity `json:"severity" toml:"severity"`
}

// CheckSeverity contains optional per-code overrides.
type CheckSeverity struct {
	UnknownName string `json:"unknown_name" toml:"unknown_name"`
	Unused      string `json:"unused" toml:"unused"`

	// RejectedSyntax covers syntax that Bazel or Buck2 rejects in the kind of file.
	RejectedSyntax string `json:"rejected_syntax" toml:"rejected_syntax"`
}

// TestConfig contains test runner configuration.
type TestConfig struct {
	// Timeout is the per-test timeout (e.g., "30s", "1m").
	Timeout Duration `json:"timeout" toml:"timeout"`

	// Parallel controls parallelism: "auto", "1", or a specific number.
	Parallel string `json:"parallel" toml:"parallel"`

	// Prelude is a list of prelude files to load before tests.
	Prelude []string `json:"prelude" toml:"prelude"`

	// Stubs is a list of Starlark files with host names for every file.
	Stubs []string `json:"stubs" toml:"stubs"`

	// Repos maps a repository name to a local directory, for loads such as
	// "@name//pkg:file.bzl".
	Repos map[string]string `json:"repos" toml:"repos"`

	// Prefix is the test function prefix (default: "test_").
	Prefix string `json:"prefix" toml:"prefix"`

	// FailFast stops on first test failure.
	FailFast bool `json:"fail_fast" toml:"fail_fast"`

	// Verbose enables verbose output.
	Verbose bool `json:"verbose" toml:"verbose"`

	// Coverage contains coverage configuration.
	Coverage CoverageConfig `json:"coverage" toml:"coverage"`
}

// CoverageConfig contains coverage-specific settings.
type CoverageConfig struct {
	// Enabled enables coverage collection.
	Enabled bool `json:"enabled" toml:"enabled"`

	// FailUnder fails if coverage is below this percentage.
	FailUnder float64 `json:"fail_under" toml:"fail_under"`

	// Output is the coverage output file path.
	Output string `json:"output" toml:"output"`

	// Repos names the mapped repositories whose files count in coverage.
	Repos []string `json:"repos" toml:"repos"`
}

// LintConfig contains unified linter configuration.
type LintConfig struct {
	// Enable is a list of rules or categories to enable.
	Enable []string `json:"enable" toml:"enable"`

	// Disable is a list of rules or patterns to disable.
	Disable []string `json:"disable" toml:"disable"`

	// WarningsAsErrors treats warnings as errors.
	WarningsAsErrors bool `json:"warnings_as_errors" toml:"warnings_as_errors"`

	// Rules changes how single rules report, by rule name.
	Rules map[string]LintRule `json:"rules" toml:"rules"`

	// Bans forbid calls and loads.
	Bans []LintBan `json:"ban" toml:"ban"`

	// Requirements name the arguments that calls must pass.
	Requirements []LintRequirement `json:"require" toml:"require"`

	// Checks are rules in Starlark, which only skylint --plugins runs.
	Checks []LintCheck `json:"check" toml:"check"`
}

// ValidateCoverageThreshold reports an error unless v is a finite percentage
// in [0, 100]. NaN and Inf would otherwise make every threshold comparison
// false and silently disable enforcement.
func ValidateCoverageThreshold(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return fmt.Errorf("invalid coverage threshold %v: must be between 0 and 100", v)
	}
	return nil
}

// Duration wraps time.Duration for TOML/JSON string parsing.
type Duration struct {
	time.Duration
	// Set reports whether the value was explicitly specified, so that an
	// explicit zero ("0s") can be distinguished from "unset".
	Set bool
}

// UnmarshalText implements encoding.TextUnmarshaler for Duration.
func (d *Duration) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		d.Duration = 0
		d.Set = false
		return nil
	}
	dur, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", string(text), err)
	}
	if dur < 0 {
		return fmt.Errorf("duration must be nonnegative: %q", string(text))
	}
	d.Duration = dur
	d.Set = true
	return nil
}

// MarshalText implements encoding.TextMarshaler for Duration.
func (d Duration) MarshalText() ([]byte, error) {
	if d.Duration == 0 && !d.Set {
		return nil, nil
	}
	return []byte(d.Duration.String()), nil
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() *Config {
	return &Config{
		Test: TestConfig{
			Timeout:  Duration{Duration: 30 * time.Second},
			Parallel: "",
			Prefix:   "test_",
		},
	}
}

// ErrStarlarkConfig is returned for a config that only package loader can read.
var ErrStarlarkConfig = errors.New("a Starlark config has to be executed")

// LoadStaticConfig loads a config that is plain data. It never executes one:
// for a Starlark file it returns ErrStarlarkConfig without reading the file.
func LoadStaticConfig(path string) (*Config, error) {
	ext := filepath.Ext(path)
	switch ext {
	case ".toml":
		return LoadTOMLConfig(path)
	case ".sky", ".star":
		return nil, fmt.Errorf("%s: %w", path, ErrStarlarkConfig)
	default:
		return nil, fmt.Errorf("unsupported config file extension: %s (expected .sky, .star, or .toml)", ext)
	}
}

// FindConfig returns the path of the config file for startDir, or "" if there is
// none. It does not read the file.
//
// Resolution order:
//  1. If SKY_CONFIG env var is set, use that path
//  2. Walk up from startDir to the git root looking for config files
//
// In each directory, config files are checked in this order:
//   - config.sky (canonical Starlark)
//   - sky.star (legacy Starlark)
//   - sky.toml (TOML)
//
// If multiple config files exist in the same directory, an error is returned.
func FindConfig(startDir string) (string, error) {
	paths, err := FindConfigs(startDir)
	if err != nil || len(paths) == 0 {
		return "", err
	}
	if len(paths) > 1 {
		var names []string
		for _, path := range paths {
			names = append(names, filepath.Base(path))
		}
		return "", fmt.Errorf("%w: found %s in %s", ErrConflict, strings.Join(names, ", "), filepath.Dir(paths[0]))
	}
	return paths[0], nil
}

// FindConfigs is FindConfig for a caller that can go on when a directory has
// several config files: it returns all of them, in the order above.
func FindConfigs(startDir string) ([]string, error) {
	// Check environment variable first
	if envPath := os.Getenv(EnvConfig); envPath != "" {
		return []string{envPath}, nil
	}

	if startDir == "" {
		var err error
		startDir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("getting working directory: %w", err)
		}
	}

	// Make path absolute
	absDir, err := filepath.Abs(startDir)
	if err != nil {
		return nil, fmt.Errorf("resolving path: %w", err)
	}

	// Find git root to limit search
	gitRoot := findGitRoot(absDir)

	// Walk up the directory tree
	dir := absDir
	for {
		// Check for config files in this directory
		if paths := configsInDir(dir); len(paths) > 0 {
			return paths, nil
		}

		// Stop at git root
		if gitRoot != "" && dir == gitRoot {
			return nil, nil
		}

		// Move to parent
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, nil // reached filesystem root
		}
		dir = parent
	}
}

// configsInDir returns the config files in a directory, in priority order.
func configsInDir(dir string) []string {
	var paths []string
	for _, name := range []string{ConfigSky, ConfigStarLegacy, ConfigTOML} {
		if path := filepath.Join(dir, name); fileExists(path) {
			paths = append(paths, path)
		}
	}
	return paths
}

// fileExists returns true if the file exists.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// findGitRoot finds the git repository root from a starting directory.
// Returns empty string if not in a git repository.
func findGitRoot(startDir string) string {
	dir := startDir
	for {
		gitPath := filepath.Join(dir, ".git")
		if fileExists(gitPath) {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "" // reached filesystem root
		}
		dir = parent
	}
}

// MergeTestFiles resolves config entries relative to their config file and
// appends explicit entries in caller order. Explicit paths remain unchanged.
func MergeTestFiles(configPath string, configured, explicit []string) []string {
	dir := ""
	if configPath != "" {
		dir = filepath.Dir(configPath)
	}
	result := make([]string, 0, len(configured)+len(explicit))
	for _, path := range configured {
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		result = append(result, path)
	}
	return append(result, explicit...)
}

// Merge merges the other config into this one.
// Non-zero values from other override values in c.
func (c *Config) Merge(other *Config) {
	if other == nil {
		return
	}

	// Merge test config
	if other.Test.Timeout.Duration != 0 || other.Test.Timeout.Set {
		c.Test.Timeout = other.Test.Timeout
	}
	if other.Test.Parallel != "" {
		c.Test.Parallel = other.Test.Parallel
	}
	if len(other.Test.Prelude) > 0 {
		c.Test.Prelude = append(c.Test.Prelude, other.Test.Prelude...)
	}
	if len(other.Test.Stubs) > 0 {
		c.Test.Stubs = append(c.Test.Stubs, other.Test.Stubs...)
	}
	for name, dir := range other.Test.Repos {
		if c.Test.Repos == nil {
			c.Test.Repos = make(map[string]string)
		}
		c.Test.Repos[name] = dir
	}
	if other.Test.Prefix != "" {
		c.Test.Prefix = other.Test.Prefix
	}
	if other.Test.FailFast {
		c.Test.FailFast = true
	}
	if other.Test.Verbose {
		c.Test.Verbose = true
	}

	// Merge coverage config
	if other.Test.Coverage.Enabled {
		c.Test.Coverage.Enabled = true
	}
	if other.Test.Coverage.FailUnder != 0 {
		c.Test.Coverage.FailUnder = other.Test.Coverage.FailUnder
	}
	if other.Test.Coverage.Output != "" {
		c.Test.Coverage.Output = other.Test.Coverage.Output
	}
	if len(other.Test.Coverage.Repos) > 0 {
		c.Test.Coverage.Repos = append(c.Test.Coverage.Repos, other.Test.Coverage.Repos...)
	}

	// Merge lint config
	if len(other.Lint.Enable) > 0 {
		c.Lint.Enable = append(c.Lint.Enable, other.Lint.Enable...)
	}
	if len(other.Lint.Disable) > 0 {
		c.Lint.Disable = append(c.Lint.Disable, other.Lint.Disable...)
	}
	if other.Lint.WarningsAsErrors {
		c.Lint.WarningsAsErrors = true
	}
	for name, rule := range other.Lint.Rules {
		if c.Lint.Rules == nil {
			c.Lint.Rules = make(map[string]LintRule)
		}
		c.Lint.Rules[name] = rule
	}
	c.Lint.Bans = append(c.Lint.Bans, other.Lint.Bans...)
	c.Lint.Requirements = append(c.Lint.Requirements, other.Lint.Requirements...)
	c.Lint.Checks = append(c.Lint.Checks, other.Lint.Checks...)

	// Merge dialect config. The first matching rule wins, so those of other
	// go before.
	if other.Dialect.Default != "" {
		c.Dialect.Default = other.Dialect.Default
	}
	c.Dialect.Definitions = slices.Concat(other.Dialect.Definitions, c.Dialect.Definitions)
	c.Dialect.Rules = slices.Concat(other.Dialect.Rules, c.Dialect.Rules)
}
