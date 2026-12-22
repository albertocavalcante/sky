package skyconfig

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadTOMLConfig(t *testing.T) {
	tests := []struct {
		name    string
		content string
		check   func(t *testing.T, cfg *Config)
		wantErr bool
	}{
		{
			name: "basic test config",
			content: `
[test]
timeout = "60s"
parallel = "auto"
prelude = ["test/helpers.star"]
prefix = "test_"
fail_fast = true
verbose = true
`,
			check: func(t *testing.T, cfg *Config) {
				if cfg.Test.Timeout.Duration != 60*time.Second {
					t.Errorf("timeout = %v, want 60s", cfg.Test.Timeout.Duration)
				}
				if cfg.Test.Parallel != "auto" {
					t.Errorf("parallel = %q, want %q", cfg.Test.Parallel, "auto")
				}
				if len(cfg.Test.Prelude) != 1 || cfg.Test.Prelude[0] != "test/helpers.star" {
					t.Errorf("prelude = %v, want [test/helpers.star]", cfg.Test.Prelude)
				}
				if cfg.Test.Prefix != "test_" {
					t.Errorf("prefix = %q, want %q", cfg.Test.Prefix, "test_")
				}
				if !cfg.Test.FailFast {
					t.Error("fail_fast = false, want true")
				}
				if !cfg.Test.Verbose {
					t.Error("verbose = false, want true")
				}
			},
		},
		{
			name: "coverage config",
			content: `
[test.coverage]
enabled = true
fail_under = 80.5
output = "coverage.json"
`,
			check: func(t *testing.T, cfg *Config) {
				if !cfg.Test.Coverage.Enabled {
					t.Error("coverage.enabled = false, want true")
				}
				if cfg.Test.Coverage.FailUnder != 80.5 {
					t.Errorf("coverage.fail_under = %v, want 80.5", cfg.Test.Coverage.FailUnder)
				}
				if cfg.Test.Coverage.Output != "coverage.json" {
					t.Errorf("coverage.output = %q, want %q", cfg.Test.Coverage.Output, "coverage.json")
				}
			},
		},
		{
			name: "lint config",
			content: `
[lint]
enable = ["all"]
disable = ["native-*"]
warnings_as_errors = true
`,
			check: func(t *testing.T, cfg *Config) {
				if len(cfg.Lint.Enable) != 1 || cfg.Lint.Enable[0] != "all" {
					t.Errorf("lint.enable = %v, want [all]", cfg.Lint.Enable)
				}
				if len(cfg.Lint.Disable) != 1 || cfg.Lint.Disable[0] != "native-*" {
					t.Errorf("lint.disable = %v, want [native-*]", cfg.Lint.Disable)
				}
				if !cfg.Lint.WarningsAsErrors {
					t.Error("lint.warnings_as_errors = false, want true")
				}
			},
		},
		{
			name:    "empty config",
			content: "",
			check: func(t *testing.T, cfg *Config) {
				// Should parse without error
			},
		},
		{
			name:    "invalid toml",
			content: "this is not valid toml [[[",
			wantErr: true,
		},
		{
			name: "invalid duration",
			content: `
[test]
timeout = "not-a-duration"
`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create temp file
			tmpDir := t.TempDir()
			configPath := filepath.Join(tmpDir, "sky.toml")
			if err := os.WriteFile(configPath, []byte(tt.content), 0o644); err != nil {
				t.Fatalf("failed to write test config: %v", err)
			}

			cfg, err := LoadTOMLConfig(configPath)
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadTOMLConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}

func TestConfigMerge(t *testing.T) {
	base := DefaultConfig()
	base.Test.Timeout = Duration{Duration: 30 * time.Second}
	base.Test.Parallel = "auto"
	base.Test.Repos = map[string]string{"a": "old", "b": "kept"}

	other := &Config{
		Test: TestConfig{
			Repos:    map[string]string{"a": "new"},
			Timeout:  Duration{Duration: 60 * time.Second},
			Prelude:  []string{"helpers.star"},
			Coverage: CoverageConfig{Repos: []string{"dep"}},
			Stubs:    []string{"host.star"},
			FailFast: true,
		},
	}

	base.Merge(other)

	if r := base.Test.Repos; len(r) != 2 || r["a"] != "new" || r["b"] != "kept" {
		t.Errorf("repos = %v", r)
	}
	if base.Test.Timeout.Duration != 60*time.Second {
		t.Errorf("timeout = %v, want 60s", base.Test.Timeout.Duration)
	}
	if base.Test.Parallel != "auto" {
		t.Errorf("parallel = %q, want %q (should keep original)", base.Test.Parallel, "auto")
	}
	if len(base.Test.Coverage.Repos) != 1 || base.Test.Coverage.Repos[0] != "dep" {
		t.Errorf("coverage repos = %v, want [dep]", base.Test.Coverage.Repos)
	}
	if len(base.Test.Stubs) != 1 || base.Test.Stubs[0] != "host.star" {
		t.Errorf("stubs = %v, want [host.star]", base.Test.Stubs)
	}
	if len(base.Test.Prelude) != 1 || base.Test.Prelude[0] != "helpers.star" {
		t.Errorf("prelude = %v, want [helpers.star]", base.Test.Prelude)
	}
	if !base.Test.FailFast {
		t.Error("fail_fast = false, want true")
	}
}

func TestDuration(t *testing.T) {
	tests := []struct {
		input   string
		want    time.Duration
		wantErr bool
	}{
		{"30s", 30 * time.Second, false},
		{"1m", 1 * time.Minute, false},
		{"1h30m", 90 * time.Minute, false},
		{"", 0, false},
		{"invalid", 0, true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			var d Duration
			err := d.UnmarshalText([]byte(tt.input))
			if (err != nil) != tt.wantErr {
				t.Fatalf("UnmarshalText(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if err == nil && d.Duration != tt.want {
				t.Errorf("UnmarshalText(%q) = %v, want %v", tt.input, d.Duration, tt.want)
			}
		})
	}
}

func TestMerge_ExplicitZeroTimeout(t *testing.T) {
	base := DefaultConfig()
	other := &Config{}
	if err := other.Test.Timeout.UnmarshalText([]byte("0s")); err != nil {
		t.Fatal(err)
	}
	base.Merge(other)
	if base.Test.Timeout.Duration != 0 || !base.Test.Timeout.Set {
		t.Errorf("explicit 0s timeout lost in merge: %+v", base.Test.Timeout)
	}
	base = DefaultConfig()
	base.Merge(&Config{})
	if base.Test.Timeout.Duration != 30*time.Second {
		t.Errorf("unset timeout should keep default, got %v", base.Test.Timeout)
	}
}

func TestDurationExplicitZeroRoundTrips(t *testing.T) {
	var d Duration
	if err := d.UnmarshalText([]byte("0s")); err != nil {
		t.Fatal(err)
	}
	text, err := d.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	var back Duration
	if err := back.UnmarshalText(text); err != nil {
		t.Fatal(err)
	}
	if !back.Set || back.Duration != 0 {
		t.Errorf("round trip of explicit 0s: got %+v (text %q), want Set=true", back, text)
	}

	// An unset duration stays unset.
	text, _ = Duration{}.MarshalText()
	var unset Duration
	if err := unset.UnmarshalText(text); err != nil {
		t.Fatal(err)
	}
	if unset.Set {
		t.Errorf("unset duration became set (text %q)", text)
	}
}

func TestTOMLDefaultsMatchStarlarkDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sky.toml")
	if err := os.WriteFile(path, []byte("[lint]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadTOMLConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Test.Timeout.Duration != DefaultConfig().Test.Timeout.Duration || cfg.Test.Prefix != DefaultConfig().Test.Prefix {
		t.Fatalf("defaults: %+v", cfg.Test)
	}
}

// A Starlark config is refused by its name, before the file is opened.
func TestLoadStaticConfig(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"config.sky", "sky.star"} {
		if _, err := LoadStaticConfig(filepath.Join(dir, name)); !errors.Is(err, ErrStarlarkConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	path := filepath.Join(dir, "sky.toml")
	if err := os.WriteFile(path, []byte("[lint]\ndisable = [\"load\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg, err := LoadStaticConfig(path); err != nil || len(cfg.Lint.Disable) != 1 {
		t.Errorf("sky.toml: %+v, %v", cfg, err)
	}
}

// Discovery reads a parent directory's config, but never one from above the
// repository, which belongs to someone else's project.
func TestFindConfigWalksUpToGitRoot(t *testing.T) {
	t.Setenv(EnvConfig, "")
	top := t.TempDir()
	repo := filepath.Join(top, "repo")
	sub := filepath.Join(repo, "a", "b")
	for _, dir := range []string{sub, filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(dir string) string {
		t.Helper()
		path := filepath.Join(dir, ConfigTOML)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	find := func(want string) {
		t.Helper()
		if got, err := FindConfig(sub); err != nil || got != want {
			t.Errorf("FindConfig = %q, %v; want %q", got, err, want)
		}
	}

	above := write(top)
	find("")

	root := write(repo)
	find(root)

	// Outside a repository the walk continues upwards.
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	find(above)
}
