package skyconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLintPoliciesInTOML(t *testing.T) {
	path := filepath.Join(t.TempDir(), ConfigTOML)
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`
[[lint.ban]]
id = "acme/no-genrule"
call = "genrule"
allow_loaded = true
message = "Use acme_genrule."

[[lint.ban]]
id = "acme/no-old-load"
load = "//old:defs.bzl"
message = "Use //new:defs.bzl."

[[lint.require]]
id = "acme/test-size"
call = "*_test"
args = ["size"]
severity = "error"
`)
	config, err := LoadTOMLConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Lint.Bans) != 2 || config.Lint.Bans[0].Call != "genrule" || len(config.Lint.Requirements) != 1 || config.Lint.Requirements[0].Args[0] != "size" {
		t.Fatalf("got %+v", config.Lint)
	}

	// Invalid require args (empty or non-identifier).
	for _, req := range []string{
		"[[lint.require]]\nid = \"a/b\"\ncall = \"x\"\nargs = []\n",
		"[[lint.require]]\nid = \"a/b\"\ncall = \"x\"\nargs = [\"1bad\"]\n",
	} {
		write(req)
		if _, err := LoadTOMLConfig(path); err == nil || !strings.Contains(err.Error(), "args needs") {
			t.Errorf("%q: got %v, want args error", req, err)
		}
	}

	write("[[lint.require]]\nid = \"a/b\"\ncall = \"a\"\nargs = [\"b\"]\nallow_loaded = true\n")
	if _, err := LoadTOMLConfig(path); err == nil || !strings.Contains(err.Error(), `unknown key "lint.require.allow_loaded"`) {
		t.Errorf("allow_loaded of a requirement: got %v", err)
	}

	for text, want := range map[string]string{
		`call = "a"` + "\n" + `message = "m"`:                                                       "id must be namespace/name",
		`id = "genrule"` + "\n" + `call = "a"` + "\n" + `message = "m"`:                             "id must be namespace/name",
		`id = "a/b"` + "\n" + `message = "m"`:                                                       "exactly one of call and load",
		`id = "a/b"` + "\n" + `call = "a"` + "\n" + `load = "b"` + "\n" + `message = "m"`:           "exactly one of call and load",
		`id = "a/b"` + "\n" + `call = "a"` + "\n" + `symbols = ["x"]` + "\n" + `message = "m"`:      "symbols needs load",
		`id = "a/b"` + "\n" + `load = "a"` + "\n" + `allow_loaded = true` + "\n" + `message = "m"`:  "allow_loaded needs call",
		`id = "a/b"` + "\n" + `load = "a"` + "\n" + `allow_loaded = false` + "\n" + `message = "m"`: "allow_loaded needs call",
		`id = "a/b"` + "\n" + `call = "a"`:                                                          "message is required",
		`id = "a/b"` + "\n" + `call = "["` + "\n" + `message = "m"`:                                 "with * as a wildcard",
		`id = "a/b"` + "\n" + `call = "load"` + "\n" + `message = "m"`:                              "a load is not a call",
		`id = "a/b"` + "\n" + `call = "genrule()"` + "\n" + `message = "m"`:                         "with * as a wildcard",
		`id = "a/b"` + "\n" + `load = "x"` + "\n" + `symbols = []` + "\n" + `message = "m"`:         "symbols is empty",
		`id = "a/b"` + "\n" + `load = "//bazel:*"` + "\n" + `message = "m"`:                         "load has no wildcards",
		`id = "a/b"` + "\n" + `load = "x"` + "\n" + `symbols = ["a b"]` + "\n" + `message = "m"`:    "symbols must be names",
		`id = "a/b"` + "\n" + `call = "a"` + "\n" + `message = " "`:                                 "message is required",
		`id = "a/b"` + "\n" + `call = "a"` + "\n" + `message = "m"` + "\n" + `severity = "fatal"`:   "severity must be",
		`id = "a/b"` + "\n" + `cal = "a"` + "\n" + `message = "m"`:                                  `unknown key "lint.ban.cal"`,
	} {
		write("[[lint.ban]]\n" + text + "\n")
		if _, err := LoadTOMLConfig(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", text, err, want)
		}
	}
	write("[[lint.ban]]\nid = \"a/b\"\ncall = \"x\"\nmessage = \"m\"\n\n[[lint.require]]\nid = \"a/b\"\ncall = \"y\"\nargs = [\"z\"]\n")
	if _, err := LoadTOMLConfig(path); err == nil || !strings.Contains(err.Error(), "has this id") {
		t.Errorf("duplicate id: got %v", err)
	}
}

func TestPolicyNames(t *testing.T) {
	for _, tc := range []struct {
		check     func(string) bool
		good, bad []string
	}{
		{isPolicyID, []string{"a/b", "acme-x/test_size2"}, []string{"a", "a/", "/b", "a/b/c", "A/b", "1a/b", "a-/b", "a/b_", "a b/c"}},
		{isCallPattern, []string{"a", "*", "*_test", "native.*", "ctx.actions.run", "A9?"}, []string{"", "a.", ".a", "a..b", "9a", "a()", " a", "a/b", "[ab]"}},
		{func(s string) bool { return !notIdentifier(s) }, []string{"a", "_a", "A1"}, []string{"", "1a", "a b", "a.b", "a*"}},
	} {
		for _, name := range tc.good {
			if !tc.check(name) {
				t.Errorf("%q is refused", name)
			}
		}
		for _, name := range tc.bad {
			if tc.check(name) {
				t.Errorf("%q is accepted", name)
			}
		}
	}
}

func TestLintCheckMistakes(t *testing.T) {
	const good = "[[lint.check]]\nid = \"acme/x\"\nfile = \"lint/x.star\"\nfunction = \"f\"\n"
	config, err := loadTOMLText(t, good)
	if err != nil || len(config.Lint.Checks) != 1 {
		t.Fatalf("checks = %v, error %v", config, err)
	}
	for _, test := range []struct{ text, want string }{
		{strings.Replace(good, "acme/x", "x", 1), "namespace/name"},
		{good + good, "another"},
		{good + "[[lint.ban]]\nid = \"acme/x\"\ncall = \"a\"\nmessage = \"m\"\n", "another"},
		{strings.Replace(good, "lint/x.star", "../x.star", 1), "file must be"},
		{strings.Replace(good, "lint/x.star", "/x.star", 1), "file must be"},
		{strings.Replace(good, "lint/x.star", ".", 1), "file must be"},
		{strings.Replace(good, "lint/x.star", "./", 1), "file must be"},
		{strings.Replace(good, "lint/x.star", "lint/..", 1), "file must be"},
		{strings.Replace(good, "lint/x.star", "C:/lint/x.star", 1), "file must be"},
		{strings.Replace(good, "lint/x.star", "", 1), "file must be"},
		{strings.Replace(good, "\"f\"", "\"\"", 1), "function"},
		{good + "severity = \"fatal\"\n", "severity"},
		{good + "funtion = \"f\"\n", "funtion"},
	} {
		if _, err := loadTOMLText(t, test.text); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: error = %v, want one naming %q", test.text, err, test.want)
		}
	}
}
