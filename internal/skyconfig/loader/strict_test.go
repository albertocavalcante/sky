package loader

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.starlark.net/starlark"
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
[test.coverage]
enabled = true
fail_under = 80.5
output = "c.json"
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
            "coverage": {"enabled": True, "fail_under": 80.5, "output": "c.json"},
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

// An unknown table is reported without looking into it. It can even hold
// itself, which would never end.
func TestUnknownTableIsNotSearched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.sky")
	for body, want := range map[string]string{
		"{'zz': {'a': {'b': 1}, 3: 4}}":       `unknown key "zz"`,
		"{'lint': {'zz': {'a': 1}}, 'yy': 1}": `unknown key "lint.zz"`,
		"{3: {'a': 1}}":                       `unknown key "<int key 3>"`,
		"loop('zz')":                          `unknown key "zz"`,
		"loop('lint')":                        `unknown key "lint.lint"`,
	} {
		source := "def loop(key):\n    d = {}\n    d[key] = d\n    return d\n\ndef configure():\n    return " + body + "\n"
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", body, err, want)
		}
	}
	d := starlark.NewDict(1)
	inner := starlark.NewDict(1)
	_ = inner.SetKey(starlark.String("a"), starlark.None)
	_ = d.SetKey(starlark.String("zz"), inner)
	if got := unknownDictKeys(d, "", nil); len(got) != 1 {
		t.Errorf("unknown keys = %q, want only zz", got)
	}
}
