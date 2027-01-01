package loader

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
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
stubs = ["host.star"]
prefix = "t_"
fail_fast = true
verbose = true
[test.repos]
rules_x = "../rules_x"
"rules_x+" = "third_party/x"
"a.b" = "c"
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
            "stubs": ["host.star"],
            "prefix": "t_", "fail_fast": True, "verbose": True,
            "repos": {"rules_x": "../rules_x", "rules_x+": "third_party/x", "a.b": "c"},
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
	if !slices.Equal(a.Test.Stubs, []string{"host.star"}) || !slices.Equal(b.Test.Stubs, a.Test.Stubs) {
		t.Errorf("stubs = %v / %v", a.Test.Stubs, b.Test.Stubs)
	}
	want := map[string]string{"rules_x": "../rules_x", "rules_x+": "third_party/x", "a.b": "c"}
	if !maps.Equal(a.Test.Repos, want) || !maps.Equal(b.Test.Repos, want) {
		t.Errorf("repos = %v / %v, want %v", a.Test.Repos, b.Test.Repos, want)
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

// A dot joins tables only in messages. A key that contains one is never read, so
// it must be an error, or a coverage gate can be off without a word.
func TestDottedKeysAreRejected(t *testing.T) {
	const note = `use nested tables, such as {"test": {"coverage": {"fail_under": 90}}}`
	for body, want := range map[string]string{
		`{"test": {"coverage.fail_under": 90}}`:          `unknown key "test.coverage.fail_under"`,
		`{"test.coverage.fail_under": 90}`:               `unknown key "test.coverage.fail_under"`,
		`{"test.coverage": {"fail_under": 90}}`:          `unknown key "test.coverage"`,
		`{"dialect.default": "buck2"}`:                   `unknown key "dialect.default"`,
		`{"dialect": {"rules": [{"rules.use": "x"}]}}`:   `unknown key "dialect.rules.rules.use"`,
		`{"dialect.rules": [{"use": "buck2"}]}`:          `unknown key "dialect.rules"`,
		`{"test": {"repos.a": "x"}}`:                     `unknown key "test.repos.a"`,
		`{"test": {"repos.*": "x"}}`:                     `unknown key "test.repos.*"`,
		`{"test": {"coverage.fail_unde": 90}}`:           `(did you mean "test.coverage.fail_under"?)`,
		`{"coverage": {"fail_under": 90}, "a.b": "c.d"}`: `unknown key "a.b"`,
	} {
		for _, name := range []string{"config.sky", "sky.star"} {
			path := filepath.Join(t.TempDir(), name)
			source := "def configure():\n    return " + body + "\n"
			if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}

			_, err := LoadConfig(path)
			if err == nil {
				t.Errorf("%s: %s: no error", name, body)
				continue
			}
			msg := err.Error()
			if !strings.Contains(msg, want) || !strings.Contains(msg, note) {
				t.Errorf("%s: %s: error %q, want %q and %q", name, body, msg, want, note)
			}
		}
	}
}

// The hint shows a path with dots, so a message about config.sky says how to write
// it. It must not suggest the very key that it refuses.
func TestUnknownKeyHintForDictionaries(t *testing.T) {
	load := func(name, source string) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadConfig(path)
		if err == nil {
			t.Fatalf("%s: no error", source)
		}
		return err.Error()
	}

	exact := load("config.sky", "def configure():\n    return {\"test.coverage.fail_under\": 90}\n")
	if strings.Contains(exact, "did you mean") {
		t.Errorf("suggests the refused key: %s", exact)
	}

	typo := load("config.sky", "def configure():\n    return {\"fail_unde\": 90}\n")
	if !strings.Contains(typo, `did you mean "test.coverage.fail_under"`) || !strings.Contains(typo, "use nested tables") {
		t.Errorf("does not say how to write the suggested key: %s", typo)
	}

	toml := load("sky.toml", "[test]\nfail_unde = 90\n")
	if strings.Contains(toml, "nested tables") {
		t.Errorf("dotted keys are fine in TOML: %s", toml)
	}
}

// The names in test.repos are free, their values are not. A table can hold
// itself, which must not be followed.
func TestReposMustMapNamesToStrings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.sky")
	for body, want := range map[string]string{
		`{"repos": "x"}`:             "repos must be a dict",
		`{"repos": {1: "x"}}`:        "repos key must be a string",
		`{"repos": {"a": ["x"]}}`:    `repos["a"] must be a string`,
		`{"repos": {"a": {"b": 1}}}`: `repos["a"] must be a string`,
		`{"repos": loop("a")}`:       `repos["a"] must be a string, got dict`,
		`loop("repos")`:              `repos["repos"] must be a string, got dict`,
	} {
		source := "def loop(key):\n    d = {}\n    d[key] = d\n    return d\n\ndef configure():\n    return {\"test\": " + body + "}\n"
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("test = %s: error %v, want %q", body, err, want)
		}
	}
}

func TestPolicyPathLists(t *testing.T) {
	for _, format := range []string{"toml", "starlark"} {
		for _, kind := range []string{"ban", "require"} {
			for _, tc := range []struct{ name, key, value, want string }{
				{"omitted", "", "", ""},
				{"paths", "paths", `["src/**"]`, ""},
				{"exclude", "exclude_paths", `["vendor/**"]`, ""},
				{"empty paths", "paths", `[]`, "paths"},
				{"empty exclude", "exclude_paths", `[]`, "exclude_paths"},
				{"invalid pattern", "paths", `["../x"]`, "paths"},
				{"absolute", "paths", `["/x"]`, "paths"},
				{"drive", "paths", `["C:/x"]`, "paths"},
				{"invalid exclude", "exclude_paths", `["a["]`, "exclude_paths"},
				{"wrong type", "paths", `"src"`, "paths"},
				{"wrong item", "exclude_paths", `[1]`, "exclude_paths"},
				{"unknown", "pathz", `["src"]`, "pathz"},
			} {
				t.Run(format+"/"+kind+"/"+tc.name, func(t *testing.T) {
					dir := t.TempDir()
					name := "sky.toml"
					base := "id = \"acme/rule\"\ncall = \"x\"\n"
					if kind == "ban" {
						base += "message = \"avoid\"\n"
					} else {
						base += "args = [\"tags\"]\n"
					}
					content := "[[lint." + kind + "]]\n" + base
					if tc.key != "" {
						content += tc.key + " = " + tc.value + "\n"
					}
					if format == "starlark" {
						name = "config.sky"
						fields := `"id": "acme/rule", "call": "x"`
						if kind == "ban" {
							fields += `, "message": "avoid"`
						} else {
							fields += `, "args": ["tags"]`
						}
						if tc.key != "" {
							fields += `, "` + tc.key + `": ` + tc.value
						}
						content = "def configure():\n    return {\"lint\": {\"" + kind + "\": [{" + fields + "}]}}\n"
					}
					path := filepath.Join(dir, name)
					if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
					cfg, err := LoadConfig(path)
					if tc.want != "" {
						if err == nil || !strings.Contains(err.Error(), tc.want) {
							t.Fatalf("got %v, want %q", err, tc.want)
						}
						if tc.value == "[]" && !strings.Contains(err.Error(), "lint."+kind+"[0] (acme/rule)") {
							t.Fatalf("missing rule context: %v", err)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					var paths, exclude []string
					if kind == "ban" {
						paths, exclude = cfg.Lint.Bans[0].Paths, cfg.Lint.Bans[0].ExcludePaths
					} else {
						paths, exclude = cfg.Lint.Requirements[0].Paths, cfg.Lint.Requirements[0].ExcludePaths
					}
					if tc.key == "paths" && !slices.Equal(paths, []string{"src/**"}) ||
						tc.key == "exclude_paths" && !slices.Equal(exclude, []string{"vendor/**"}) ||
						tc.key != "paths" && paths != nil || tc.key != "exclude_paths" && exclude != nil {
						t.Fatalf("paths = %#v, exclude_paths = %#v", paths, exclude)
					}
				})
			}
		}
	}
}
