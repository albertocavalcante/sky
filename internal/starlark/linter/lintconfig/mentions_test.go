package lintconfig

import (
	"os"
	"path/filepath"
	"testing"
)

// A list of checks is found in both formats, and the table of skycheck, which
// has the same name, is not taken for one.
func TestMentionsPolicies(t *testing.T) {
	for _, tc := range []struct {
		file, text string
		want       bool
	}{
		{"sky.toml", "[lint]\ncheck = [{id = \"a/b\"}]\n", true},
		{"sky.toml", "[[lint.check]]\n", true},
		{"sky.toml", "[[lint.ban]]\n", true},
		{"sky.toml", "[[lint.ban]\n", true},
		{"sky.toml", "[[lint.require]]\n", true},
		{"sky.toml", "  require = [{id = \"a/b\"}]\n", true},
		{"sky.toml", "[lint.checked]\nfoo = 1\n", false},
		{"sky.toml", "[check]\nstrict = true\n", false},
		{"x.yaml", "a: b", false},
		{"x.json", `{"lint": {"check": [{"id": "a/b"}]}}`, true},
		{"x.json", `{"lint": {"ban": []}}`, true},
		{"x.json", `{"check": {"strict": true}}`, false},

		{"config.sky", `x = {"lint": {"ban": []}}`, true},
		{"config.sky", `x = {"lint": {"require": []}}`, true},
		{"config.sky", `x = {"lint": {"check": [{"id": "a/b"}]}}`, true},
		{"config.sky", `x = {"lint": {"check": my_checks()}}`, true},
		{"config.sky", `x = {"lint": dict(ban = [])}`, true},
		{"config.sky", `x = dict(lint = dict(check = []))`, true},
		{"config.sky", "x = {}\nx[\"ban\"] = []", true},
		{"config.sky", "x = {}\nx[\"check\"] = []", true},
		{"sky.star", `x = {"lint": {"ban": []}}`, true},
		{"config.sky", "x = (", true}, // nobody can tell

		{"config.sky", "# We used to \"ban\" glob here\nx = {\"test\": {\"prefix\": \"x\"}}", false},
		{"config.sky", "x = 'We used to \"ban\" glob'", false},
		{"config.sky", "'''\nban = 1\n'''", false},
		{"config.sky", "\ufeffx = {}", false},
		{"config.sky", `x = {"check": {"strict": True}}`, false},
		{"config.sky", `x = {"check": ({"strict": True})}`, false},
		{"config.sky", `x = dict(check = dict(strict = True))`, false},
		{"config.sky", "x = {}\nx[\"check\"] = {}", false},
	} {
		path := filepath.Join(t.TempDir(), tc.file)
		if err := os.WriteFile(path, []byte(tc.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := MentionsPolicies(path); got != tc.want {
			t.Errorf("%s %q: %v", tc.file, tc.text, got)
		}
	}
}
