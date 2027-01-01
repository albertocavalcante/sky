package lintconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/skyconfig/loader"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindPrecedence(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	dir := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Each file wins over the ones written before it.
	for _, step := range []struct {
		name string
		json bool
	}{{"sky.toml", false}, {"a/config.sky", false}, {"a/b/sky.star", false}, {".skylint.json", true}, {"a/.skylint.json", true}} {
		path := filepath.Join(root, step.name)
		write(t, path, "")
		if got, err := Find(dir); err != nil || got != (Source{Path: path, JSON: step.json}) {
			t.Errorf("after %s: %+v, %v", step.name, got, err)
		}
		if !IsConfigName(filepath.Base(path)) {
			t.Errorf("%s is not a config name", step.name)
		}
	}
	if IsConfigName("a.star") {
		t.Error("a.star is a config name")
	}
}

func TestLoad(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	if cfg, err := (Source{}).Load(loader.LoadConfig); err != nil || len(cfg.Disable) != 0 {
		t.Errorf("no file: %+v, %v", cfg, err)
	}
	for name, content := range map[string]string{
		".skylint.json": `{"disable": ["load"]}`,
		"sky.toml":      "[lint]\ndisable = [\"load\"]\n",
		"config.sky":    "def configure():\n    return {\"lint\": {\"disable\": [\"load\"]}}\n",
	} {
		path := filepath.Join(dir, name)
		write(t, path, content)
		cfg, err := Source{Path: path, JSON: name == ".skylint.json"}.Load(loader.LoadConfig)
		if err != nil || !slices.Equal(cfg.Disable, []string{"load"}) {
			t.Errorf("%s: %+v, %v", name, cfg, err)
		}
	}
	missing := filepath.Join(dir, "missing.toml")
	t.Setenv("SKY_CONFIG", missing)
	source, err := Find(dir + "/none")
	if err != nil || source.Path != filepath.Join(dir, ".skylint.json") {
		t.Errorf("JSON does not win over SKY_CONFIG: %+v, %v", source, err)
	}
	if _, err := (Source{Path: missing}).Load(loader.LoadConfig); err == nil || !strings.Contains(err.Error(), "SKY_CONFIG") {
		t.Errorf("missing SKY_CONFIG file: %v", err)
	}
	if !IsConfigName("missing.toml") {
		t.Error("the SKY_CONFIG file is not a config name")
	}
}

func TestExcludeOnlyPolicy(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	config := filepath.Join(dir, "sky.toml")
	write(t, config, `[[lint.ban]]
id = "team/old"
call = "old"
message = "Use new"
exclude_paths = ["vendor", "**/generated"]

[[lint.ban]]
id = "team/all"
call = "old"
message = "Use new"
`)
	cfg, err := (Source{Path: config}).Load(loader.LoadConfig)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"project/lib.star":               true,
		"project/Vendor/lib.star":        true,
		"project/vendor/lib.star":        false,
		"project/generated/lib.star":     false,
		"project/app/generated/lib.star": false,
		"project-old/lib.star":           false,
	} {
		file := filepath.Join(root, name)
		if got := cfg.Policies[0].AppliesTo(file); got != want {
			t.Errorf("%s: got %t, want %t", name, got, want)
		}
		if !cfg.Policies[1].AppliesTo(file) {
			t.Errorf("unscoped rule skipped %s", name)
		}
	}
}
