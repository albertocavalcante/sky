package skyconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The names in test.repos are free, but it must be a table. The decoder alone
// ignores any other value.
func TestFreeFormTableMustBeATable(t *testing.T) {
	load := func(content string) (*Config, error) {
		path := filepath.Join(t.TempDir(), "sky.toml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadTOMLConfig(path)
	}
	for _, content := range []string{
		"[test]\nrepos = \"x\"\n",
		"[test]\nrepos = [\"a\"]\n",
		"[test]\nrepos = []\n",
		"[test]\nrepos = 1\n",
		"test.repos = true\n",
		"test = {repos = 2020-01-01}\n",
		"[[test.repos]]\na = \"x\"\n",
		"[test]\nrepos = [{a = \"x\"}]\n",
	} {
		if _, err := load(content); err == nil || !strings.Contains(err.Error(), "test.repos must be a table") {
			t.Errorf("%q: error = %v", content, err)
		}
	}
	for _, content := range []string{
		"[test.repos]\na = \"x\"\n",
		"[test]\nrepos = {a = \"x\"}\n",
		"[test]\nrepos.a = \"x\"\n",
		"test.repos.a = \"x\"\n",
		"test = {repos = {a = \"x\"}}\n",
	} {
		cfg, err := load(content)
		if err != nil || cfg.Test.Repos["a"] != "x" {
			t.Errorf("%q: config %v, error %v", content, cfg, err)
		}
	}
	if _, err := load("[test.repos]\n"); err != nil {
		t.Errorf("empty table: %v", err)
	}
}
