package linter

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestLoadConfig_ValidFile verifies loading a valid config file.
func TestLoadConfig_ValidFile(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "test-config.json")

	configJSON := `{
  "enable": ["all"],
  "disable": ["test-rule"],
  "warnings_as_errors": true,
  "rules": {
    "some-rule": {
      "severity": "error",
      "options": {
        "key": "value"
      }
    }
  }
}`

	if err := os.WriteFile(configPath, []byte(configJSON), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	config, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if len(config.Enable) != 1 || config.Enable[0] != "all" {
		t.Errorf("Enable: got %v, want [all]", config.Enable)
	}
	if len(config.Disable) != 1 || config.Disable[0] != "test-rule" {
		t.Errorf("Disable: got %v, want [test-rule]", config.Disable)
	}
	if !config.WarningsAsErrors {
		t.Error("WarningsAsErrors should be true")
	}
	if _, exists := config.Rules["some-rule"]; !exists {
		t.Error("Rules should contain some-rule")
	}
}

// TestLoadConfig_MissingFile verifies error handling for missing config file.
func TestLoadConfig_MissingFile(t *testing.T) {
	_, err := LoadConfig("/nonexistent/path/config.json")
	if err == nil {
		t.Error("Expected error for missing config file, got nil")
	}
}

// TestLoadConfig_EmptyPath verifies default behavior with empty path.
func TestLoadConfig_EmptyPath(t *testing.T) {
	// Change to a temp directory that has no .skylint.json
	tmpDir := t.TempDir()
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Failed to get working directory: %v", err)
	}
	defer func() {
		if err := os.Chdir(oldWd); err != nil {
			t.Errorf("Failed to restore working directory: %v", err)
		}
	}()

	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	config, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig with empty path failed: %v", err)
	}

	// Should return default config
	if config == nil {
		t.Error("Expected default config, got nil")
	}
}

// TestLoadConfig_SearchParentDirs verifies config file search in parent directories.
func TestLoadConfig_SearchParentDirs(t *testing.T) {
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "sub", "nested")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("Failed to create nested directory: %v", err)
	}

	configPath := filepath.Join(tmpDir, ".skylint.json")
	configJSON := `{"enable": ["all"]}`
	if err := os.WriteFile(configPath, []byte(configJSON), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Failed to get working directory: %v", err)
	}
	defer func() {
		if err := os.Chdir(oldWd); err != nil {
			t.Errorf("Failed to restore working directory: %v", err)
		}
	}()

	if err := os.Chdir(subDir); err != nil {
		t.Fatalf("Failed to change to sub directory: %v", err)
	}

	config, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if len(config.Enable) != 1 || config.Enable[0] != "all" {
		t.Errorf("Config from parent dir not loaded correctly")
	}
}

// TestLoadConfig_InvalidJSON verifies error handling for invalid JSON.
func TestLoadConfig_InvalidJSON(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "invalid.json")

	if err := os.WriteFile(configPath, []byte("{invalid json}"), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	_, err := LoadConfig(configPath)
	if err == nil {
		t.Error("Expected error for invalid JSON, got nil")
	}
}

// TestLoadConfig_EmptyFile verifies handling of empty config file.
func TestLoadConfig_EmptyFile(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "empty.json")

	if err := os.WriteFile(configPath, []byte("{}"), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	config, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed for empty config: %v", err)
	}

	if config.Enable != nil && len(config.Enable) > 0 {
		t.Errorf("Enable should be empty, got %v", config.Enable)
	}
	if config.WarningsAsErrors {
		t.Error("WarningsAsErrors should be false")
	}
}

// TestLoadConfig_UnknownFields verifies that unknown keys are rejected with a
// message naming the key and the file, and a hint for near misses.
func TestLoadConfig_UnknownFields(t *testing.T) {
	tests := []struct {
		name string
		json string
		want []string
	}{
		{"near miss", `{"warnings_as_error": true}`, []string{`"warnings_as_error"`, "did you mean", `"warnings_as_errors"`}},
		{"far miss has no hint", `{"zzzzzzzz": 1}`, []string{`"zzzzzzzz"`}},
		{"several keys", `{"enabel": ["all"], "unknown_field": 1}`, []string{`"enabel"`, `"enable"`, `"unknown_field"`}},
		{"rule override key", `{"rules": {"print": {"severty": "error"}}}`, []string{`"severty"`, `"severity"`, "print"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "bad.json")
			if err := os.WriteFile(configPath, []byte(tt.json), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadConfig(configPath)
			if err == nil {
				t.Fatal("LoadConfig accepted an unknown key")
			}
			for _, w := range append(tt.want, configPath) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}

	t.Run("no hint for far miss", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "far.json")
		if err := os.WriteFile(configPath, []byte(`{"zzzzzzzz": 1}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(configPath); err == nil || strings.Contains(err.Error(), "did you mean") {
			t.Errorf("error = %v, want no hint", err)
		}
	})
}

// TestLoadConfig_AllFields verifies all config fields are parsed correctly.
func TestLoadConfig_AllFields(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "full-config.json")

	configJSON := `{
  "enable": ["correctness", "style"],
  "disable": ["native-*", "deprecated-*"],
  "warnings_as_errors": true,
  "rules": {
    "load-on-top": {
      "severity": "warning",
      "options": {
        "allow_after_docstring": true
      }
    },
    "unused-variable": {
      "severity": "error"
    }
  }
}`

	if err := os.WriteFile(configPath, []byte(configJSON), 0644); err != nil {
		t.Fatalf("Failed to write config file: %v", err)
	}

	config, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	// Verify Enable
	expectedEnable := []string{"correctness", "style"}
	if diff := cmp.Diff(expectedEnable, config.Enable); diff != "" {
		t.Errorf("Enable mismatch (-want +got):\n%s", diff)
	}

	// Verify Disable
	expectedDisable := []string{"native-*", "deprecated-*"}
	if diff := cmp.Diff(expectedDisable, config.Disable); diff != "" {
		t.Errorf("Disable mismatch (-want +got):\n%s", diff)
	}

	// Verify WarningsAsErrors
	if !config.WarningsAsErrors {
		t.Error("WarningsAsErrors should be true")
	}

	// Verify Rules
	if len(config.Rules) != 2 {
		t.Errorf("Expected 2 rule configs, got %d", len(config.Rules))
	}

	loadRule, exists := config.Rules["load-on-top"]
	if !exists {
		t.Error("load-on-top rule config not found")
	} else {
		if loadRule.Severity != "warning" {
			t.Errorf("load-on-top severity: got %s, want warning", loadRule.Severity)
		}
		if allow, ok := loadRule.Options["allow_after_docstring"].(bool); !ok || !allow {
			t.Error("load-on-top options not parsed correctly")
		}
	}

	unusedVar, exists := config.Rules["unused-variable"]
	if !exists {
		t.Error("unused-variable rule config not found")
	} else {
		if unusedVar.Severity != "error" {
			t.Errorf("unused-variable severity: got %s, want error", unusedVar.Severity)
		}
	}
}

// TestParseSeverity verifies severity string parsing.
func TestParseSeverity(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected Severity
		wantErr  bool
	}{
		{"error", "error", SeverityError, false},
		{"warning", "warning", SeverityWarning, false},
		{"info", "info", SeverityInfo, false},
		{"hint", "hint", SeverityHint, false},
		{"unknown", "unknown", 0, true},
		{"empty", "", 0, true},
		{"uppercase", "ERROR", 0, true}, // Case-sensitive
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parseSeverity(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Error("Expected error, got nil")
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if result != tt.expected {
					t.Errorf("Got severity %v, want %v", result, tt.expected)
				}
			}
		})
	}
}

// TestConfig_ApplyToRegistry is a placeholder for integration testing with Registry.
// The full test would require a mock Registry or actual Registry instance.
func TestConfig_ApplyToRegistry(t *testing.T) {
	// This would require the Registry type to be available.
	// For now, we test the logic through the main binary's integration tests.
	t.Skip("Requires Registry implementation - tested via integration tests")
}

func TestApplyToRegistry_SeverityErrorOverride(t *testing.T) {
	reg := NewRegistry()
	rule := &Rule{Name: "r", Severity: SeverityWarning, Run: func(*Pass) (any, error) { return nil, nil }}
	if err := reg.Register(rule); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Rules: map[string]RuleConfigOverride{"r": {Severity: "error"}}}
	if err := cfg.ApplyToRegistry(reg); err != nil {
		t.Fatal(err)
	}
	got := reg.GetConfig("r")
	if !got.SeverityOverride || got.Severity != SeverityError {
		t.Errorf("GetConfig = %+v, want an explicit error override", got)
	}

	bad := &Config{Rules: map[string]RuleConfigOverride{"r": {Severity: "fatal"}}}
	if err := bad.ApplyToRegistry(reg); err == nil || !strings.Contains(err.Error(), "fatal") {
		t.Errorf("unknown severity error = %v", err)
	}
	for _, c := range []struct {
		cfg  *Config
		want string
	}{
		{&Config{Enable: []string{"nope"}}, "nope"},
		{&Config{Disable: []string{"nada"}}, "nada"},
	} {
		if err := c.cfg.ApplyToRegistry(reg); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("unknown name %q error = %v", c.want, err)
		}
	}
}

func TestLoadConfigAllowsSchemaString(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".skylint.json")
	if err := os.WriteFile(path, []byte(`{"$schema":"https://example.test/schema.json","warnings_as_errors":true}`), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil || !cfg.WarningsAsErrors {
		t.Fatalf("config=%+v err=%v", cfg, err)
	}
	if err := os.WriteFile(path, []byte(`{"$schema":42}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("accepted non-string schema")
	}
	if err := os.WriteFile(path, []byte(`{"$schema":null}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("accepted null schema")
	}
}

// "all" in either list is the starting point, and the other names refine it.
func TestConfig_ApplyToRegistry_All(t *testing.T) {
	for _, tt := range []struct {
		name            string
		enable, disable []string
		want            []string
	}{
		{"enable after disable all", []string{"a1"}, []string{"all"}, []string{"a1"}},
		{"enable a category after disable all", []string{"b"}, []string{"all"}, []string{"b1", "b2"}},
		{"disable wins for one name", []string{"a1", "b1"}, []string{"all", "a1"}, []string{"b1"}},
		{"disable all only", nil, []string{"all"}, nil},
		{"all in both", []string{"all"}, []string{"all"}, nil},
		{"no all", []string{"b1"}, []string{"a1"}, []string{"b1", "b2"}},
		{"disable after enable all, which includes rules off by default", []string{"all"}, []string{"a1"}, []string{"b1", "b2", "off"}},
		{"enable a rule off by default", []string{"off"}, []string{"all"}, []string{"off"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			registry := NewRegistry()
			run := func(*Pass) (any, error) { return nil, nil }
			if err := registry.Register(&Rule{Name: "a1", Doc: "a1", Category: "a", Run: run}, &Rule{Name: "b1", Doc: "b1", Category: "b", Run: run}, &Rule{Name: "b2", Doc: "b2", Category: "b", Run: run}, &Rule{Name: "off", Doc: "off", Category: "c", DisabledByDefault: true, Run: run}); err != nil {
				t.Fatal(err)
			}
			if err := (&Config{Enable: tt.enable, Disable: tt.disable}).ApplyToRegistry(registry); err != nil {
				t.Fatal(err)
			}
			rules, err := registry.EnabledRules()
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range rules {
				got = append(got, r.Name)
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("enabled = %v, want %v", got, tt.want)
			}
		})
	}
}

// A glob selects every rule that it matches and no other.
func TestRegistryEnableGlob(t *testing.T) {
	r := NewRegistry()
	for _, name := range []string{"unused-load", "unused-var", "print"} {
		if err := r.Register(&Rule{Name: name, Category: "style"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Disable("all"); err != nil {
		t.Fatal(err)
	}
	if err := r.Enable("unused-*"); err != nil {
		t.Fatal(err)
	}
	rules, err := r.EnabledRules()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rule := range rules {
		got = append(got, rule.Name)
	}
	slices.Sort(got)
	if want := []string{"unused-load", "unused-var"}; !slices.Equal(got, want) {
		t.Errorf("enabled = %v, want %v", got, want)
	}
	if err := r.Enable("zzz-*"); !errors.Is(err, ErrUnknownRule) {
		t.Errorf("err = %v, want ErrUnknownRule", err)
	}
}

// A config that turns off a rule of an older buildtools still works.
func TestDisableRemovedRule(t *testing.T) {
	r := NewRegistry()
	if err := r.Disable("canonical-repository", "external-path"); err != nil {
		t.Errorf("Disable: %v", err)
	}
	if err := r.Enable("canonical-repository"); !errors.Is(err, ErrUnknownRule) {
		t.Errorf("Enable: err = %v, want ErrUnknownRule", err)
	}
}
