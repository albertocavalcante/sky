package skylint

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

// buck2Macro is the example of #456, in the layout of a repository that builds
// with both Bazel and Buck2.
const (
	buck2Macro = "def f(name):\n    \"\"\"d\"\"\"\n    native.java_library(name = name)\n"
	bazelLoad  = "load(\"@rules_java//java:java_library.bzl\", \"java_library\")\n"
)

// enterTree fills a new directory, makes it the current one and returns it.
func enterTree(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	writeTree(t, dir, files)
	t.Chdir(dir)
	return dir
}

func lint(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = RunWithIO(context.Background(), args, nil, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestFixFollowsTheDialect(t *testing.T) {
	const config = "[dialect]\ndefault = \"buck2\"\n[[dialect.rules]]\npaths = [\"third_party/bazel\"]\nuse = \"bazel\"\n"
	const configSky = "def configure():\n    return {\"dialect\": {\"default\": \"buck2\"}}\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		args  []string
		dir   string // where the command runs
		fixed map[string]bool
	}{
		{"two markers", nil, nil, "", map[string]bool{"a.bzl": false, "third_party/bazel/a.bzl": false}},
		{"nearer marker", map[string]string{"third_party/bazel/WORKSPACE": ""}, nil, "", map[string]bool{"a.bzl": false, "third_party/bazel/a.bzl": true}},
		{"one of the two set aside", map[string]string{"sky.toml": "[dialect]\ndefault = \"bazel\"\n"}, nil, "", map[string]bool{"a.bzl": true}},
		{"flag", nil, []string{"--dialect=buck2"}, "", map[string]bool{"a.bzl": false, "third_party/bazel/a.bzl": false}},
		{"config", map[string]string{"sky.toml": config}, nil, "", map[string]bool{"a.bzl": false, "third_party/bazel/a.bzl": true}},
		{"config above", map[string]string{"sky.toml": config}, nil, "third_party", map[string]bool{"a.bzl": false, "third_party/bazel/a.bzl": true}},
		{"flag over config", map[string]string{"sky.toml": config}, []string{"--dialect=bazel"}, "", map[string]bool{"a.bzl": true, "third_party/bazel/a.bzl": true}},
		{"Starlark config", map[string]string{"config.sky": configSky}, nil, "", map[string]bool{"a.bzl": false}},
		{"rules in JSON", map[string]string{"sky.toml": config, ".skylint.json": "{}"}, nil, "", map[string]bool{"a.bzl": false, "third_party/bazel/a.bzl": true}},
		{"rules in --config", map[string]string{"sky.toml": config, "r.json": "{}"}, []string{"--config=r.json"}, "", map[string]bool{"a.bzl": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{".buckconfig": "", "MODULE.bazel": "", "a.bzl": buck2Macro, "third_party/bazel/a.bzl": buck2Macro}
			for name, content := range tc.files {
				files[name] = content
			}
			root := enterTree(t, files)
			t.Chdir(filepath.Join(root, tc.dir))
			code, stdout, stderr := lint(append(tc.args, "--disable=module-docstring", "--fix", root)...)
			if code == exitError {
				t.Fatalf("stdout=%s stderr=%s", stdout, stderr)
			}
			for name, fixed := range tc.fixed {
				got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
				if err != nil {
					t.Fatal(err)
				}
				if fixed && !strings.HasPrefix(string(got), bazelLoad) || !fixed && string(got) != buck2Macro {
					t.Errorf("%s (Bazel fix expected: %v):\n%s", name, fixed, got)
				}
			}
		})
	}
}

// Fixes for one host need a file of that host. Findings do not.
func TestFixFollowsTheMarkers(t *testing.T) {
	for _, tc := range []struct {
		markers     string
		fixed, told bool
		found       bool
	}{
		{"", true, false, true},
		{"MODULE.bazel", true, false, true},
		{".buckconfig", false, false, false},
		{".buckconfig MODULE.bazel", false, true, true},
	} {
		files := map[string]string{"a.bzl": buck2Macro, "x/b.bzl": buck2Macro}
		for _, name := range strings.Fields(tc.markers) {
			files[name] = ""
		}
		root := enterTree(t, files)
		_, stdout, stderr := lint("--disable=module-docstring", ".")
		if got := strings.Count(stdout, "(native-java-library)"); (got == 2) != tc.found {
			t.Errorf("%q: %d findings:\n%s%s", tc.markers, got, stdout, stderr)
		}
		// Without --fix, one note for the run gives the reason. JSON has it for each file.
		reason := "skylint: note: found " + filepath.Join(root, ".buckconfig") + " and " + filepath.Join(root, "MODULE.bazel") + ", so "
		if got := strings.Count(noDir(stderr), noDir(reason)); (got == 1) != tc.told || !tc.told && stderr != "" || strings.Count(stderr, "\n") > 1 {
			t.Errorf("%q: stderr without --fix:\n%s", tc.markers, stderr)
		}
		if _, _, stderr := lint("--format=json", "."); stderr != "" {
			t.Errorf("%q: stderr with JSON:\n%s", tc.markers, stderr)
		}
		_, diff, _ := lint("--disable=module-docstring", "--fix", "--diff", ".")
		if (diff != "") != tc.fixed {
			t.Errorf("%q: diff:\n%s", tc.markers, diff)
		}
		_, _, stderr = lint("--disable=module-docstring", "--fix", ".")
		note := "note: 2 fix(es) for Bazel not applied: found " + filepath.Join(root, ".buckconfig") + " and " + filepath.Join(root, "MODULE.bazel") + "; set [dialect]"
		if got := strings.Count(noDir(stderr), noDir(note)); (got == 1) != tc.told || strings.Count(stderr, "note: ") != got {
			t.Errorf("%q: stderr:\n%s", tc.markers, stderr)
		}
		got, err := os.ReadFile("a.bzl")
		if err != nil {
			t.Fatal(err)
		}
		if fixed := strings.HasPrefix(string(got), bazelLoad); fixed != tc.fixed || !fixed && string(got) != buck2Macro {
			t.Errorf("%q:\n%s", tc.markers, got)
		}
	}
}

// Removing a load is only safe in Bazel's files, so it needs a certain dialect too.
func TestUnusedLoadFollowsTheMarkers(t *testing.T) {
	const source = "\"\"\"D.\"\"\"\n\nload(\":t.bzl\", \"unused\")\n\nX = 1\n"
	for markers, want := range map[string]struct{ fixed, told bool }{
		"":                         {true, false},
		"MODULE.bazel":             {true, false},
		".buckconfig":              {false, false},
		".buckconfig MODULE.bazel": {false, true},
	} {
		files := map[string]string{"a.bzl": source}
		for _, name := range strings.Fields(markers) {
			files[name] = ""
		}
		enterTree(t, files)
		if _, stdout, _ := lint("a.bzl"); !strings.Contains(stdout, "(load)") {
			t.Errorf("%q: no finding: %s", markers, stdout)
		}
		_, _, stderr := lint("--fix", "a.bzl")
		if told := strings.Contains(stderr, "note: 1 fix(es) for Bazel not applied: found "); told != want.told {
			t.Errorf("%q: %s", markers, stderr)
		}
		got, err := os.ReadFile("a.bzl")
		if err != nil {
			t.Fatal(err)
		}
		if fixed := !strings.Contains(string(got), "load("); fixed != want.fixed || !fixed && string(got) != source {
			t.Errorf("%q:\n%s", markers, got)
		}
	}
}

func TestJSONTellsTheDialects(t *testing.T) {
	enterTree(t, map[string]string{".buckconfig": "", "a.bzl": "\"\"\"D.\"\"\"\n", "x/MODULE.bazel": "", "x/b.bzl": buck2Macro})
	_, stdout, stderr := lint("--format=json", ".")
	var report struct {
		Files    []any
		Dialects []classifier.FileDialect
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatal(err, stderr)
	}
	var got []string
	for _, d := range report.Dialects {
		got = append(got, filepath.ToSlash(d.Path)+" "+d.Dialect+" "+d.Reason.By+" "+d.Reason.File)
	}
	want := []string{"a.bzl buck2 marker .buckconfig", "x/MODULE.bazel bazel name ", "x/b.bzl bazel marker x/MODULE.bazel"}
	if !slices.Equal(got, want) || len(report.Files) != 1 {
		t.Errorf("dialects = %q, want %q; %d files with findings", got, want, len(report.Files))
	}
}

// A file that names its host keeps it, so a flag for a whole tree is safe.
func TestDialectFlagKeepsFilesOfOneHost(t *testing.T) {
	const call = "java_library(\n    name = \"a\",\n    srcs = [\"A.java\"],\n)\n"
	enterTree(t, map[string]string{"MODULE.bazel": "", "BUILD.bazel": call, "sub/BUCK": call, "sub/BUILD": call})
	args := []string{"--disable=all", "--enable=native-java-library", "--format=compact", "."}
	for flag, want := range map[string][]string{
		"--dialect=buck2":    {"BUILD.bazel"},
		"--dialect=starlark": {"BUILD.bazel"},
		"--dialect=bazel":    {"BUILD.bazel", filepath.Join("sub", "BUILD")},
	} {
		_, stdout, stderr := lint(append([]string{flag}, args...)...)
		lines := strings.Split(strings.TrimSpace(stdout), "\n")
		if len(lines) != len(want) {
			t.Errorf("%s: %s%s, want findings in %v", flag, stdout, stderr, want)
			continue
		}
		for i, file := range want {
			if !strings.HasPrefix(lines[i], file+":") {
				t.Errorf("%s: %q, want a finding in %s", flag, lines[i], file)
			}
		}
	}
}

func TestDialectErrors(t *testing.T) {
	const names = "(expected bazel, buck2, starlark)"
	enterTree(t, map[string]string{"a.bzl": buck2Macro, "sky.toml": "[dialect]\ndefault = \"tilt\"\n", ".skylint.json": "{}"})
	for _, args := range [][]string{{"--dialect=buck", "a.bzl"}, {"--dialect=", "a.bzl"}, {"a.bzl"}} {
		if code, stdout, stderr := lint(args...); code != exitError || stdout != "" || !strings.Contains(stderr, names) {
			t.Errorf("%v: code=%d stdout=%s stderr=%s", args, code, stdout, stderr)
		}
	}
	if _, _, stderr := lint("a.bzl"); !strings.Contains(stderr, "sky.toml: dialect.default") {
		t.Errorf("the error does not say where the name is: %s", stderr)
	}
}

// A JSON file that selects the rules keeps skylint from running config.sky, and
// only a sky.toml that is not valid stops it. want is all of stdout, and note says
// whether stderr has more than without the project files.
func TestJSONRulesDoNotRunTheConfig(t *testing.T) {
	const (
		endless  = "def configure():\n    for _ in range(1000000000):\n        pass\n"
		withKey  = "def configure():\n    return {\"dialect\": {\"default\": \"buck2\"}}\n"
		buckTOML = "[dialect]\ndefault = \"buck2\"\n"
	)
	enterTree(t, map[string]string{"a.bzl": buck2Macro, ".skylint.json": "{}", "r.json": "{}"})
	type result struct {
		code           int
		stdout, stderr string
	}
	run := func(args ...string) (r result) {
		r.code, r.stdout, r.stderr = lint(args...)
		return r
	}
	plain := map[string]result{"": run("a.bzl"), "r.json": run("--config=r.json", "a.bzl")}
	if !strings.Contains(plain[""].stdout, "native-java-library") {
		t.Fatalf("no Bazel finding: %+v", plain[""])
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		env   string
		note  bool // about dialects that are not used
		buck2 bool
		warns bool // about SKY_CONFIG
		fails string
	}{
		{name: "endless config.sky", files: map[string]string{"config.sky": endless}},
		{name: "foreign config.sky", files: map[string]string{"config.sky": "core.workflow(\n"}},
		{name: "unknown key in config.sky", files: map[string]string{"config.sky": "def configure():\n    return {\"zz\": 1}\n"}},
		{name: "table in config.sky", files: map[string]string{"config.sky": withKey}, note: true},
		{name: "table in sky.star", files: map[string]string{"sky.star": withKey}, note: true},
		{name: "two files", files: map[string]string{"config.sky": endless, "sky.toml": "[test]\nverbose = true\n"}},
		{name: "two files, table in TOML", files: map[string]string{"config.sky": endless, "sky.toml": buckTOML}, buck2: true},
		{name: "two files, table in Starlark", files: map[string]string{"config.sky": withKey, "sky.toml": ""}, note: true},
		{name: "SKY_CONFIG names no file", env: "gone.toml", warns: true},
		{name: "SKY_CONFIG names no Starlark file", env: "gone.sky", warns: true},
		{name: "SKY_CONFIG names a directory", files: map[string]string{"dir.toml/x": ""}, env: "dir.toml", warns: true},
		{name: "SKY_CONFIG names another format", files: map[string]string{"x.yaml": "a: 1\n"}, env: "x.yaml", warns: true},
		{name: "SKY_CONFIG names a table", files: map[string]string{"x.toml": buckTOML}, env: "x.toml", buck2: true},
		{name: "unknown key in sky.toml", files: map[string]string{"sky.toml": "[zz]\n"}, fails: `unknown key "zz"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"a.bzl": buck2Macro, ".skylint.json": "{}", "r.json": "{}"}
			for name, content := range tc.files {
				files[name] = content
			}
			enterTree(t, files)
			t.Setenv("SKY_CONFIG", tc.env)
			for config, want := range plain {
				args := []string{"a.bzl"}
				if config != "" {
					args = []string{"--config=" + config, "a.bzl"}
				}
				got := run(args...)
				if tc.fails != "" {
					if got.code != exitError || got.stdout != "" || !strings.Contains(got.stderr, tc.fails) {
						t.Errorf("%v: %+v, want an error", args, got)
					}
				} else if tc.buck2 {
					if strings.Contains(got.stdout, "native-java-library") || got.code != exitWarning {
						t.Errorf("%v: %+v, want no Bazel finding", args, got)
					}
				} else {
					if start := "skylint: warning: SKY_CONFIG: "; tc.warns {
						line, rest, _ := strings.Cut(got.stderr, "\n")
						if !strings.HasPrefix(line, start) || !strings.Contains(line, tc.env) || !strings.HasSuffix(line, "; its dialects are not used") {
							t.Errorf("%v: no warning: %s", args, got.stderr)
						}
						got.stderr = rest
					}
					notes := strings.Count(got.stderr, "its dialects are not used")
					if tc.note != (notes == 1) || !tc.note && noDir(got.stderr) != noDir(want.stderr) || got.code != want.code || got.stdout != want.stdout {
						t.Errorf("%v: %+v, without the files %+v", args, got, want)
					}
				}
				// With the flag, no project file matters.
				if got := run(append([]string{"--dialect=bazel"}, args...)...); got.code != want.code || got.stdout != want.stdout || noDir(got.stderr) != noDir(want.stderr) {
					t.Errorf("--dialect=bazel %v: %+v, want %+v", args, got, want)
				}
			}
		})
	}
}

// The table may be in a directory above. Its rules are relative to that file, not to
// the current directory, also when a JSON file selects the lint rules.
func TestJSONRulesWithTheTableInAParent(t *testing.T) {
	dir := enterTree(t, map[string]string{
		"sky.toml":          "[[dialect.rules]]\npaths = [\"sub/lib\"]\nuse = \"buck2\"\n",
		"sub/.skylint.json": "{}",
		"sub/lib/a.bzl":     buck2Macro,
		"sub/sub/lib/a.bzl": buck2Macro,
		"sub/other/lib.bzl": buck2Macro,
	})
	t.Chdir(filepath.Join(dir, "sub"))
	if code, _, stderr := lint("--fix", "."); code == exitError {
		t.Fatal(stderr)
	}
	for path, buck2 := range map[string]bool{"lib/a.bzl": true, "sub/lib/a.bzl": false, "other/lib.bzl": false} {
		got, err := os.ReadFile(filepath.FromSlash(path))
		if err != nil {
			t.Fatal(err)
		}
		if unchanged := string(got) == buck2Macro; unchanged != buck2 {
			t.Errorf("%s: unchanged %v, want %v:\n%s", path, unchanged, buck2, got)
		}
	}
}

// noDir removes the paths of the test directories from the notice about JSON.
func noDir(stderr string) string {
	if before, after, ok := strings.Cut(stderr, "using "); ok {
		if _, rest, ok := strings.Cut(after, ".skylint.json"); ok {
			return before + rest
		}
	}
	return stderr
}

// The user gets one note about files on the command line that keep their host, and
// none about files found in a directory.
func TestDialectFlagNote(t *testing.T) {
	enterTree(t, map[string]string{"MODULE.bazel": "", "BUILD.bazel": "", "BUCK": "", "a.bzl": "", "d/MODULE.bazel": "", "WORKSPACE/a.bzl": ""})
	for args, want := range map[string]string{
		"--dialect=buck2 MODULE.bazel":                   "--dialect=buck2 does not apply to MODULE.bazel: ",
		"--dialect=buck2 a.bzl MODULE.bazel BUILD.bazel": "does not apply to MODULE.bazel and 1 more: ",
		"--dialect=buck2 a.bzl BUCK . d WORKSPACE":       "",
		"--dialect=bazel MODULE.bazel":                   "",
		"MODULE.bazel":                                   "",
	} {
		_, _, stderr := lint(strings.Fields(args)...)
		if strings.Count(stderr, "note:") != min(len(want), 1) || !strings.Contains(stderr, want) {
			t.Errorf("%s: %s, want %q", args, stderr, want)
		}
	}
}

// A walk finds the PACKAGE files of Buck2, and of no other project.
func TestWalkFindsPackageFiles(t *testing.T) {
	const src = "load(\":a.bzl\", \"A\")\n"
	for marker, want := range map[string]int{"p/.buckconfig": 2, "p/MODULE.bazel": 0} {
		enterTree(t, map[string]string{marker: "", "PACKAGE": src, "p/PACKAGE": src, "p/q/BUCK_TREE": src, "p/README": src})
		_, stdout, stderr := lint("--enable=load", ".")
		if got := strings.Count(stdout, `"A"`); got != want || stderr != "" {
			t.Errorf("%s: %d findings, want %d: %s%s", marker, got, want, stdout, stderr)
		}
	}
}

func TestDialectOwnershipJSON(t *testing.T) {
	enterTree(t, map[string]string{
		".git": "", "a.bzl": "", "BUILD": "", "BUILD.bazel": "",
		"cell/.buckconfig": "", "cell/b.bzl": "",
		"both/.buckconfig": "", "both/WORKSPACE": "", "both/c.bzl": "",
	})
	for _, flag := range []string{"", "--dialect=buck2"} {
		args := []string{"--format=json", "."}
		if flag != "" {
			args = append([]string{flag}, args...)
		}
		_, stdout, stderr := lint(args...)
		var report struct {
			Dialects []struct{ Path, Dialect, Kind, Ownership string }
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatal(err, stderr)
		}
		want := map[string]string{
			"a.bzl": "bazel bzl unowned", "BUILD": "bazel BUILD unowned",
			"BUILD.bazel": "bazel BUILD decided", "cell/b.bzl": "buck2 bzl decided",
			"both/c.bzl": "bazel bzl conflicting",
		}
		if flag != "" {
			want["a.bzl"], want["both/c.bzl"] = "buck2 bzl decided", "buck2 bzl decided"
			want["BUILD"] = "buck2 BUCK decided"
		}
		for _, d := range report.Dialects {
			path := filepath.ToSlash(d.Path)
			if expected, ok := want[path]; ok {
				if got := d.Dialect + " " + d.Kind + " " + d.Ownership; got != expected {
					t.Errorf("%s %s: got %q, want %q", flag, path, got, expected)
				}
				delete(want, path)
			}
		}
		if len(want) > 0 {
			t.Errorf("missing dialects: %v", want)
		}
	}
}
