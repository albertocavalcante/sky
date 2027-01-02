package loader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/skyconfig"
)

func TestLoadStarlarkConfig(t *testing.T) {
	tests := []struct {
		name    string
		content string
		ext     string // file extension (default: .star)
		env     map[string]string
		check   func(t *testing.T, cfg *skyconfig.Config)
		wantErr bool
	}{
		{
			name: "basic configure function",
			content: `
def configure():
    return {
        "test": {
            "timeout": "90s",
            "parallel": "4",
            "prelude": ["helpers.star"],
        },
    }
`,
			check: func(t *testing.T, cfg *skyconfig.Config) {
				if cfg.Test.Timeout.Duration != 90*time.Second {
					t.Errorf("timeout = %v, want 90s", cfg.Test.Timeout.Duration)
				}
				if cfg.Test.Parallel != "4" {
					t.Errorf("parallel = %q, want %q", cfg.Test.Parallel, "4")
				}
				if len(cfg.Test.Prelude) != 1 || cfg.Test.Prelude[0] != "helpers.star" {
					t.Errorf("prelude = %v, want [helpers.star]", cfg.Test.Prelude)
				}
			},
		},
		{
			name: "config.sky extension",
			ext:  ".sky",
			content: `
def configure():
    return {
        "test": {
            "timeout": "60s",
        },
    }
`,
			check: func(t *testing.T, cfg *skyconfig.Config) {
				if cfg.Test.Timeout.Duration != 60*time.Second {
					t.Errorf("timeout = %v, want 60s", cfg.Test.Timeout.Duration)
				}
			},
		},
		{
			name: "conditional with getenv",
			content: `
def configure():
    ci = getenv("CI", "") != ""
    return {
        "test": {
            "timeout": "120s" if ci else "30s",
            "parallel": "1" if ci else "auto",
        },
    }
`,
			env: map[string]string{"CI": "true"},
			check: func(t *testing.T, cfg *skyconfig.Config) {
				if cfg.Test.Timeout.Duration != 120*time.Second {
					t.Errorf("timeout = %v, want 120s (CI=true)", cfg.Test.Timeout.Duration)
				}
				if cfg.Test.Parallel != "1" {
					t.Errorf("parallel = %q, want %q (CI=true)", cfg.Test.Parallel, "1")
				}
			},
		},
		{
			name: "conditional without CI",
			content: `
def configure():
    ci = getenv("CI", "") != ""
    return {
        "test": {
            "timeout": "120s" if ci else "30s",
            "parallel": "1" if ci else "auto",
        },
    }
`,
			env: map[string]string{"CI": ""}, // Explicitly clear CI for this test
			check: func(t *testing.T, cfg *skyconfig.Config) {
				if cfg.Test.Timeout.Duration != 30*time.Second {
					t.Errorf("timeout = %v, want 30s (CI not set)", cfg.Test.Timeout.Duration)
				}
				if cfg.Test.Parallel != "auto" {
					t.Errorf("parallel = %q, want %q (CI not set)", cfg.Test.Parallel, "auto")
				}
			},
		},
		{
			name: "host_os and host_arch",
			content: `
def configure():
    return {
        "test": {
            "parallel": "auto" if host_os == "darwin" or host_os == "linux" else "1",
        },
    }
`,
			check: func(t *testing.T, cfg *skyconfig.Config) {
				// Should succeed without error; actual value depends on OS
				if cfg.Test.Parallel == "" {
					t.Error("parallel should be set")
				}
			},
		},
		{
			name: "duration builtin",
			content: `
def configure():
    timeout = duration("45s")
    return {
        "test": {
            "timeout": timeout,
        },
    }
`,
			check: func(t *testing.T, cfg *skyconfig.Config) {
				if cfg.Test.Timeout.Duration != 45*time.Second {
					t.Errorf("timeout = %v, want 45s", cfg.Test.Timeout.Duration)
				}
			},
		},
		{
			name: "invalid duration",
			content: `
def configure():
    return {
        "test": {
            "timeout": duration("invalid"),
        },
    }
`,
			wantErr: true,
		},
		{
			name: "coverage config",
			content: `
def configure():
    return {
        "test": {
            "coverage": {
                "enabled": True,
                "fail_under": 80,
            },
        },
    }
`,
			check: func(t *testing.T, cfg *skyconfig.Config) {
				if !cfg.Test.Coverage.Enabled {
					t.Error("coverage.enabled = false, want true")
				}
				if cfg.Test.Coverage.FailUnder != 80 {
					t.Errorf("coverage.fail_under = %v, want 80", cfg.Test.Coverage.FailUnder)
				}
			},
		},
		{
			name: "lint config",
			content: `
def configure():
    return {
        "lint": {
            "enable": ["all"],
            "disable": ["native-*"],
            "warnings_as_errors": True,
        },
    }
`,
			check: func(t *testing.T, cfg *skyconfig.Config) {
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
			name:    "missing configure function",
			content: `x = 1`,
			wantErr: true,
		},
		{
			name: "configure returns non-dict",
			content: `
def configure():
    return "not a dict"
`,
			wantErr: true,
		},
		{
			name:    "syntax error",
			content: `def configure( = {}`,
			wantErr: true,
		},
		{
			name: "parallel as int",
			content: `
def configure():
    return {
        "test": {
            "parallel": 4,
        },
    }
`,
			check: func(t *testing.T, cfg *skyconfig.Config) {
				if cfg.Test.Parallel != "4" {
					t.Errorf("parallel = %q, want %q", cfg.Test.Parallel, "4")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Set environment variables
			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			// Create temp file
			tmpDir := t.TempDir()
			ext := tt.ext
			if ext == "" {
				ext = ".star"
			}
			configPath := filepath.Join(tmpDir, "config"+ext)
			if err := os.WriteFile(configPath, []byte(tt.content), 0o644); err != nil {
				t.Fatalf("failed to write test config: %v", err)
			}

			cfg, err := LoadStarlarkConfig(configPath, DefaultStarlarkTimeout)
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadStarlarkConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}

func TestStarlarkTimeout(t *testing.T) {
	content := `
def configure():
    # Infinite loop
    while True:
        pass
    return {}
`
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.sky")
	if err := os.WriteFile(configPath, []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	start := time.Now()
	_, err := LoadStarlarkConfig(configPath, 100*time.Millisecond)
	elapsed := time.Since(start)

	if err == nil {
		t.Error("expected timeout error, got nil")
	}

	// Should complete within reasonable time of the timeout
	if elapsed > 500*time.Millisecond {
		t.Errorf("timeout took too long: %v", elapsed)
	}
}

func TestDiscoverConfig(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T, dir string)
		wantFile string
		wantErr  bool
	}{
		{
			name: "finds config.sky (canonical)",
			setup: func(t *testing.T, dir string) {
				content := `def configure():
    return {"test": {"timeout": "60s"}}
`
				if err := os.WriteFile(filepath.Join(dir, "config.sky"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantFile: "config.sky",
		},
		{
			name: "finds sky.star (legacy)",
			setup: func(t *testing.T, dir string) {
				content := `def configure():
    return {"test": {"timeout": "60s"}}
`
				if err := os.WriteFile(filepath.Join(dir, "sky.star"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantFile: "sky.star",
		},
		{
			name: "finds sky.toml",
			setup: func(t *testing.T, dir string) {
				content := `[test]
timeout = "60s"
`
				if err := os.WriteFile(filepath.Join(dir, "sky.toml"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantFile: "sky.toml",
		},
		{
			name: "prefers config.sky over sky.star",
			setup: func(t *testing.T, dir string) {
				// Create both files - should error (conflict)
				content := `def configure():
    return {}
`
				if err := os.WriteFile(filepath.Join(dir, "config.sky"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "sky.star"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true, // Conflict
		},
		{
			name: "conflict between sky.star and sky.toml",
			setup: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "sky.toml"), []byte(""), 0o644); err != nil {
					t.Fatal(err)
				}
				content := `def configure():
    return {}
`
				if err := os.WriteFile(filepath.Join(dir, "sky.star"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true, // Conflict
		},
		{
			name: "conflict between all three",
			setup: func(t *testing.T, dir string) {
				content := `def configure():
    return {}
`
				if err := os.WriteFile(filepath.Join(dir, "config.sky"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "sky.star"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "sky.toml"), []byte(""), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true, // Conflict
		},
		{
			name: "finds config in parent",
			setup: func(t *testing.T, dir string) {
				// Create subdir and config in parent
				subdir := filepath.Join(dir, "subdir")
				if err := os.MkdirAll(subdir, 0o755); err != nil {
					t.Fatal(err)
				}
				content := `[test]
timeout = "60s"
`
				if err := os.WriteFile(filepath.Join(dir, "sky.toml"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}

				// Change to subdir
				t.Chdir(subdir)
			},
			wantFile: "sky.toml",
		},
		{
			name:     "no config returns defaults",
			setup:    func(t *testing.T, dir string) {},
			wantFile: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()

			// Clear any existing SKY_CONFIG env var
			t.Setenv(skyconfig.EnvConfig, "")

			// Create a .git directory to act as the root
			if err := os.MkdirAll(filepath.Join(tmpDir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}

			tt.setup(t, tmpDir)

			// Discover from tmpDir
			cfg, configPath, err := DiscoverConfig(tmpDir)
			if (err != nil) != tt.wantErr {
				t.Fatalf("DiscoverConfig() error = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantErr {
				return
			}

			if tt.wantFile == "" {
				if configPath != "" {
					t.Errorf("expected no config file, got %q", configPath)
				}
			} else {
				if filepath.Base(configPath) != tt.wantFile {
					t.Errorf("configPath = %q, want %q", filepath.Base(configPath), tt.wantFile)
				}
			}

			if cfg == nil {
				t.Error("cfg should not be nil")
			}
		})
	}
}

func TestDiscoverConfigEnvVar(t *testing.T) {
	tmpDir := t.TempDir()

	// Create config file
	configPath := filepath.Join(tmpDir, "custom-config.sky")
	content := `def configure():
    return {"test": {"timeout": "99s"}}
`
	if err := os.WriteFile(configPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// Set SKY_CONFIG env var
	t.Setenv(skyconfig.EnvConfig, configPath)

	// Should use env var path even when there's another config
	anotherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(anotherDir, "sky.toml"), []byte("[test]\ntimeout = \"1s\""), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, foundPath, err := DiscoverConfig(anotherDir)
	if err != nil {
		t.Fatalf("DiscoverConfig() error = %v", err)
	}

	if foundPath != configPath {
		t.Errorf("foundPath = %q, want %q", foundPath, configPath)
	}

	if cfg.Test.Timeout.Duration != 99*time.Second {
		t.Errorf("timeout = %v, want 99s", cfg.Test.Timeout.Duration)
	}
}

func TestLoadConfig(t *testing.T) {
	tmpDir := t.TempDir()

	// Test TOML
	tomlPath := filepath.Join(tmpDir, "test.toml")
	if err := os.WriteFile(tomlPath, []byte(`[test]
timeout = "30s"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(tomlPath)
	if err != nil {
		t.Fatalf("LoadConfig(toml) error = %v", err)
	}
	if cfg.Test.Timeout.Duration != 30*time.Second {
		t.Errorf("timeout = %v, want 30s", cfg.Test.Timeout.Duration)
	}

	// Test .star extension
	starPath := filepath.Join(tmpDir, "test.star")
	if err := os.WriteFile(starPath, []byte(`def configure():
    return {"test": {"timeout": "45s"}}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err = LoadConfig(starPath)
	if err != nil {
		t.Fatalf("LoadConfig(star) error = %v", err)
	}
	if cfg.Test.Timeout.Duration != 45*time.Second {
		t.Errorf("timeout = %v, want 45s", cfg.Test.Timeout.Duration)
	}

	// Test .sky extension (canonical)
	skyPath := filepath.Join(tmpDir, "config.sky")
	if err := os.WriteFile(skyPath, []byte(`def configure():
    return {"test": {"timeout": "55s"}}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err = LoadConfig(skyPath)
	if err != nil {
		t.Fatalf("LoadConfig(sky) error = %v", err)
	}
	if cfg.Test.Timeout.Duration != 55*time.Second {
		t.Errorf("timeout = %v, want 55s", cfg.Test.Timeout.Duration)
	}

	// Test unsupported extension
	jsonPath := filepath.Join(tmpDir, "test.json")
	if err := os.WriteFile(jsonPath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = LoadConfig(jsonPath)
	if err == nil {
		t.Error("expected error for unsupported extension")
	}
}

func TestFailUnderRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"nan", "inf", "-inf", "-1", "101"} {
		p := filepath.Join(dir, "sky-"+v+".toml")
		if err := os.WriteFile(p, []byte("[test.coverage]\nfail_under = "+v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := skyconfig.LoadTOMLConfig(p); err == nil {
			t.Errorf("toml fail_under=%s accepted", v)
		}
	}
	for _, v := range []string{"float('nan')", "float('inf')", "-5", "150", "9223372036854775808", "-9223372036854775809"} {
		p := filepath.Join(dir, "c.sky")
		src := "def configure():\n    return {'test': {'coverage': {'fail_under': " + v + "}}}\n"
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadStarlarkConfig(p, DefaultStarlarkTimeout); err == nil {
			t.Errorf("starlark fail_under=%s accepted", v)
		}
	}
	if err := skyconfig.ValidateCoverageThreshold(80); err != nil {
		t.Errorf("80 rejected: %v", err)
	}
}

func TestConfigRejectsInvalidTimeoutAndOverflowParallel(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, content string }{
		{"sky.toml", "[test]\ntimeout = '-1s'\n"},
		{"config.sky", "def configure():\n    return {'test': {'timeout': '-1s'}}\n"},
		{"sky.star", "def configure():\n    return {'test': {'parallel': 999999999999999999999999999999}}\n"},
	} {
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, []byte(tc.content), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Errorf("accepted %s", tc.name)
		}
	}
}

func TestDiscoverConfigWithTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.sky")
	source := "def configure():\n    for i in range(1000000000): pass\n    return {}\n"
	if err := os.WriteFile(path, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"", path} {
		t.Setenv(skyconfig.EnvConfig, env)
		_, _, err := DiscoverConfigWithTimeout(dir, time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "timeout") {
			t.Errorf("env %q: %v", env, err)
		}
	}
}

func TestCheckSeverityTOMLAndStarlark(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, content string }{
		{"sky.toml", "[check]\nwarnings_as_errors = true\n[check.severity]\nunknown_name = 'error'\nunused = 'warning'\nrejected_syntax = 'warning'\n"},
		{"config.sky", "def configure():\n    return {'check': {'warnings_as_errors': True, 'severity': {'unknown_name': 'error', 'unused': 'warning', 'rejected_syntax': 'warning'}}}\n"},
	} {
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, []byte(tc.content), 0644); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil || !cfg.Check.WarningsAsErrors || cfg.Check.Severity.UnknownName != "error" || cfg.Check.Severity.Unused != "warning" || cfg.Check.Severity.RejectedSyntax != "warning" {
			t.Fatalf("%s: cfg=%+v err=%v", tc.name, cfg, err)
		}
	}
}

// A section may set any one of its keys: the others keep their defaults.
func TestLoadStarlarkConfigPartialSections(t *testing.T) {
	for _, tc := range []struct {
		body string
		want func(*skyconfig.Config)
	}{
		{`{"test": {"verbose": True}}`, func(c *skyconfig.Config) { c.Test.Verbose = true }},
		{`{"test": {"timeout": "0s"}}`, func(c *skyconfig.Config) { c.Test.Timeout = skyconfig.Duration{Set: true} }},
		{`{"test": {"coverage": {"fail_under": 80}}}`, func(c *skyconfig.Config) { c.Test.Coverage.FailUnder = 80 }},
		{`{"lint": {"enable": ["a"]}}`, func(c *skyconfig.Config) { c.Lint.Enable = []string{"a"} }},
		{`{"test": {"prefix": "t_"}}`, func(c *skyconfig.Config) { c.Test.Prefix = "t_" }},
	} {
		path := filepath.Join(t.TempDir(), "config.sky")
		if err := os.WriteFile(path, []byte("def configure():\n    return "+tc.body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadConfig(path)
		want := skyconfig.DefaultConfig()
		tc.want(want)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, %v", tc.body, got, err)
		}
	}
}

func TestDiscoverConfigContextCanceled(t *testing.T) {
	t.Setenv(skyconfig.EnvConfig, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := DiscoverConfigContext(ctx, t.TempDir())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context canceled", err)
	}
}

// Exercise the execution timeout's parent, independently of the cancellation
// check before discovery. The child timeout is only a guard against a hang.
func TestStarlarkConfigParentCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.sky")
	source := "def configure():\n    for i in range(1000000000): pass\n    return {}\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(20*time.Millisecond, cancel)
	defer timer.Stop()
	_, err := loadStarlarkConfigContext(ctx, path, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("got %v, want cancellation from parent", err)
	}
}

// Some editors on Windows save files with a byte order mark.
func TestLoadConfigWithAByteOrderMark(t *testing.T) {
	for name, src := range map[string]string{
		"config.sky": "def configure():\n    return {\"test\": {\"prefix\": \"check_\"}}\n",
		"sky.toml":   "[test]\nprefix = \"check_\"\n",
	} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte("\ufeff"+src), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if cfg.Test.Prefix != "check_" {
			t.Errorf("%s: prefix = %q, want check_", name, cfg.Test.Prefix)
		}
	}
}

func TestStarlarkLintRulesValidation(t *testing.T) {
	writeAndLoad := func(body string) (*skyconfig.Config, error) {
		p := filepath.Join(t.TempDir(), "config.sky")
		if err := os.WriteFile(p, []byte("def configure():\n    return "+body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadStarlarkConfig(p, DefaultStarlarkTimeout)
	}

	cfg, err := writeAndLoad(`{"lint": {"rules": {"load": {"severity": "error"}}}}`)
	if err != nil {
		t.Fatalf("valid lint.rules failed: %v", err)
	}
	if cfg.Lint.Rules["load"].Severity != "error" {
		t.Fatalf("got %+v, want error", cfg.Lint.Rules)
	}

	for _, bad := range []string{
		`{"lint": {"rules": "not-a-dict"}}`,
		`{"lint": {"rules": {1: {"severity": "error"}}}}`,
		`{"lint": {"rules": {"load": "error"}}}`,
		`{"lint": {"rules": {"load": {"extra": "x"}}}}`,
		`{"lint": {"rules": {"load": {"severity": 123}}}}`,
		`{"lint": {"rules": {"load": {"severity": "bogus"}}}}`,
	} {
		if _, err := writeAndLoad(bad); err == nil {
			t.Errorf("accepted invalid lint.rules %s", bad)
		}
	}
}
