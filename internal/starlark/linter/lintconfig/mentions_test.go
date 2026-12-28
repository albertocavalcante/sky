package lintconfig

import (
	"os"
	"path/filepath"
	"testing"
)

// A list of checks is found in both formats, and the table of skycheck, which
// has the same name, is not taken for one.
func TestMentionsPolicies(t *testing.T) {
	for text, want := range map[string]bool{
		`return {"lint": {"check": [{"id": "a/b"}]}}`: true,
		"[lint]\ncheck = [{id = \"a/b\"}]\n":          true,
		"[[lint.check]]\n":                            true,
		"[[lint.ban]]\n":                              true,
		"[check]\nstrict = true\n":                    false,
		`return {"check": {"strict": True}}`:          false,
	} {
		path := filepath.Join(t.TempDir(), "sky.toml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := MentionsPolicies(path); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
