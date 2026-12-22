package skyconfig

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUnknownKeysAreRejected(t *testing.T) {
	tests := []struct {
		name, file, content string
		want                []string
	}{
		{
			"toml typo in nested table", "sky.toml",
			"[test.coverage]\nfail_unde = 99\n",
			[]string{`unknown key "test.coverage.fail_unde"`, `did you mean "test.coverage.fail_under"`},
		},
		{
			"toml unknown table", "sky.toml",
			"[tset]\ntimeout = \"1s\"\n",
			[]string{`unknown key "tset"`, `did you mean "test"`},
		},
		{
			"toml unrelated key gets no suggestion", "sky.toml",
			"[lint]\nzzzzzzzzzz = true\n",
			[]string{`unknown key "lint.zzzzzzzzzz"`},
		},
		{
			"starlark typo in nested table", "config.sky",
			"def configure():\n    return {\"test\": {\"coverage\": {\"fail_unde\": 99}}}\n",
			[]string{`unknown key "test.coverage.fail_unde"`, `did you mean "test.coverage.fail_under"`},
		},
		{
			"starlark unknown top-level key", "config.sky",
			"def configure():\n    return {\"tests\": {}}\n",
			[]string{`unknown key "tests"`, `did you mean "test"`},
		},
		{
			"suggests the full path of a key in another table", "sky.toml",
			"[test]\nfail_unde = 1\n",
			[]string{`unknown key "test.fail_unde"`, `did you mean "test.coverage.fail_under"`},
		},
		{
			"toml keys are exact-case", "sky.toml",
			"[test]\nTimeout = \"1s\"\n",
			[]string{`unknown key "test.Timeout"`, `did you mean "test.timeout"`},
		},
		{
			"toml table names are exact-case", "sky.toml",
			"[Test]\nverbose = true\n",
			[]string{`unknown key "Test"`, `did you mean "test"`},
		},
		{
			"starlark keys are exact-case", "config.sky",
			"def configure():\n    return {\"Test\": {}}\n",
			[]string{`unknown key "Test"`, `did you mean "test"`},
		},
		{
			"free-form keys do not hide a sibling typo", "sky.toml",
			"[test.repo]\nx = \"y\"\n",
			[]string{`unknown key "test.repo"`, `did you mean "test.repos"`},
		},
		{
			"legacy sky.star", "sky.star",
			"def configure():\n    return {\"lint\": {\"enabel\": []}}\n",
			[]string{`unknown key "lint.enabel"`, `did you mean "lint.enable"`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.file)
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadConfig(path)
			if err == nil {
				t.Fatal("LoadConfig succeeded, want unknown-key error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not name the file %s", err, path)
			}
		})
	}
}

// Every documented key of both tables must still load in both formats.
func TestAllKnownKeysAreAccepted(t *testing.T) {
	dir := t.TempDir()
	toml := filepath.Join(dir, "sky.toml")
	if err := os.WriteFile(toml, []byte(`
[test]
timeout = "60s"
parallel = "auto"
prelude = ["a.star"]
prefix = "t_"
fail_fast = true
verbose = true
[test.repos]
rules_x = "../rules_x"
"rules_x+" = "third_party/x"
[test.coverage]
enabled = true
fail_under = 80.5
output = "c.json"
repos = ["rules_x"]
[lint]
enable = ["all"]
disable = ["x"]
warnings_as_errors = true
`), 0o644); err != nil {
		t.Fatal(err)
	}
	star := filepath.Join(dir, "config.sky")
	if err := os.WriteFile(star, []byte(`
def configure():
    return {
        "test": {
            "timeout": "60s", "parallel": "auto", "prelude": ["a.star"],
            "prefix": "t_", "fail_fast": True, "verbose": True,
            "repos": {"rules_x": "../rules_x", "rules_x+": "third_party/x"},
            "coverage": {"enabled": True, "fail_under": 80.5, "output": "c.json", "repos": ["rules_x"]},
        },
        "lint": {"enable": ["all"], "disable": ["x"], "warnings_as_errors": True},
    }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := LoadConfig(toml)
	if err != nil {
		t.Fatalf("toml: %v", err)
	}
	b, err := LoadStarlarkConfig(star, 5*time.Second)
	if err != nil {
		t.Fatalf("starlark: %v", err)
	}
	if a.Test.Coverage.FailUnder != 80.5 || b.Test.Coverage.FailUnder != 80.5 || !a.Lint.WarningsAsErrors || !b.Lint.WarningsAsErrors {
		t.Errorf("values not loaded: %+v / %+v", a, b)
	}
	if !slices.Equal(a.Test.Coverage.Repos, []string{"rules_x"}) || !slices.Equal(b.Test.Coverage.Repos, a.Test.Coverage.Repos) || len(b.Test.Prelude) != 1 {
		t.Errorf("coverage repos = %v / %v, prelude = %v", a.Test.Coverage.Repos, b.Test.Coverage.Repos, b.Test.Prelude)
	}
	want := map[string]string{"rules_x": "../rules_x", "rules_x+": "third_party/x"}
	if !maps.Equal(a.Test.Repos, want) || !maps.Equal(b.Test.Repos, want) {
		t.Errorf("repos = %v / %v, want %v", a.Test.Repos, b.Test.Repos, want)
	}
}

func TestKnownKeyPathsCoverEveryConfigField(t *testing.T) {
	got := strings.Join(knownKeyPaths(), " ")
	for _, k := range []string{"test", "test.timeout", "test.coverage", "test.coverage.fail_under", "lint", "lint.warnings_as_errors"} {
		if !strings.Contains(" "+got+" ", " "+k+" ") {
			t.Errorf("knownKeyPaths missing %q: %s", k, got)
		}
	}
	if strings.Contains(got, "test.timeout.") {
		t.Errorf("Duration must be a leaf, got %s", got)
	}
}

func TestUnknownKeyMessageQuality(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sky.toml")
	if err := os.WriteFile(path, []byte("[tests]\nverbose = true\n[tests.sub]\nx = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadConfig(path)
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	if strings.Count(msg, `unknown key "`) != 1 || strings.Contains(msg, "tests.verbose") {
		t.Errorf("only the top-most unknown key should be reported: %s", msg)
	}
	if strings.Count(msg, "config "+path) != 1 {
		t.Errorf("file named more than once: %s", msg)
	}
	if !strings.Contains(msg, "newer sky") {
		t.Errorf("message should say unknown keys are always rejected: %s", msg)
	}
}

func TestSuggestKeyThreshold(t *testing.T) {
	known := knownKeyPaths()
	for key, want := range map[string]string{
		"test.coverage.fail_unde": "test.coverage.fail_under",
		"test.verbos":             "test.verbose",
		"test.zzzzzzzz":           "",
		"x":                       "",
		"test.coverage.enable":    "test.coverage.enabled",
		"test.coverage.enabel":    "test.coverage.enabled",
		"test.parallelism_level":  "",
	} {
		if got := suggestKey(key, known); got != want {
			t.Errorf("suggestKey(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestReposMustMapNamesToStrings(t *testing.T) {
	for body, want := range map[string]string{
		`"x"`:             "repos must be a dict",
		`{1: "x"}`:        "repos key must be a string",
		`{"a": ["x"]}`:    `repos["a"] must be a string`,
		`{"a": {"b": 1}}`: `repos["a"] must be a string`,
	} {
		path := filepath.Join(t.TempDir(), "config.sky")
		if err := os.WriteFile(path, []byte("def configure():\n    return {\"test\": {\"repos\": "+body+"}}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("repos = %s: error %v, want %q", body, err, want)
		}
	}
}
