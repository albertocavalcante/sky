package skycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// checkTree writes the files to a new directory, runs skycheck --json there and
// returns "file: code name" for each finding.
func checkTree(t *testing.T, files map[string]string, args ...string) []string {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	var stdout, stderr bytes.Buffer
	RunWithIO(context.Background(), append(args, "--json", "."), nil, &stdout, &stderr)
	var report jsonOutput
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("%v: %s%s", err, stdout.String(), stderr.String())
	}
	found := []string{}
	for _, d := range report.Diagnostics {
		found = append(found, filepath.ToSlash(d.File)+": "+d.Severity+" "+d.Code+" "+d.Message)
	}
	return found
}

// buck2Defs uses names and syntax of Buck2 only, and one misspelt name.
const buck2Defs = `VERSION = b"1"

load("//:x.bzl", "x")

Point = record(x = field(int), y = field(int))
my_rule = rule(impl = x, attrs = {"deps": attrs.list(attrs.dep())})
kinds = (Artifact, read_config("a", "b"))
typo = recrod(x = 1)
`

func TestDialectChoosesTheEnvironment(t *testing.T) {
	const config = "[[dialect.rules]]\npaths = [\"bazel\"]\nuse = \"bazel\"\n[[dialect.rules]]\npaths = [\"**/*.bzl\"]\nuse = \"buck2\"\n"
	onlyTypo := func(files ...string) []string {
		var want []string
		for _, file := range files {
			want = append(want, file+`: warning unknown-name undefined: recrod (did you mean record?)`)
		}
		return want
	}
	files := map[string]string{"a.bzl": buck2Defs, "sub/b.bzl": buck2Defs}
	if got, want := checkTree(t, files, "--dialect=buck2"), onlyTypo("a.bzl", "sub/b.bzl"); !slices.Equal(got, want) {
		t.Errorf("flag: %q, want %q", got, want)
	}
	files["sky.toml"] = config
	if got, want := checkTree(t, files), onlyTypo("a.bzl", "sub/b.bzl"); !slices.Equal(got, want) {
		t.Errorf("config: %q, want %q", got, want)
	}
	// The first rule wins, and the file is Bazel's again.
	files = map[string]string{"sky.toml": config, "bazel/a.bzl": buck2Defs}
	got := strings.Join(checkTree(t, files), "\n")
	for _, want := range []string{"rejected-syntax load statements", "rejected-syntax bytes literals", "undefined: attrs", "undefined: field"} {
		if !strings.Contains(got, want) {
			t.Errorf("Bazel file: no %q in\n%s", want, got)
		}
	}
	// The flag wins over both rules. Plain Starlark has none of the names.
	got = strings.Join(checkTree(t, files, "--dialect=starlark"), "\n")
	if !strings.Contains(got, "error undefined undefined: rule") || strings.Contains(got, "rejected-syntax") {
		t.Errorf("starlark:\n%s", got)
	}
}

// The command may run in any directory below the configuration file.
func TestDialectRulesFromASubdirectory(t *testing.T) {
	files := map[string]string{
		"sky.toml":      "[[dialect.rules]]\npaths = [\"sub/lib\"]\nuse = \"buck2\"\n",
		"sub/lib/a.bzl": "x = attrs\n", "sub/sub/lib/a.bzl": "x = attrs\n", "sub/cwd": "",
	}
	checkTree(t, files)
	t.Chdir("sub")
	var stdout, stderr bytes.Buffer
	RunWithIO(context.Background(), []string{"."}, nil, &stdout, &stderr)
	if out := stdout.String(); strings.Count(out, "undefined: attrs") != 1 || !strings.Contains(out, filepath.Join("sub", "lib", "a.bzl")) {
		t.Errorf("want a finding in sub/lib/a.bzl only: %s%s", out, stderr.String())
	}
}

// TARGETS is a build file: its rules come from the prelude, as in BUCK.
func TestDialectForBuck2BuildFileNames(t *testing.T) {
	const source = "cxx_library(name = \"a\")\ny = Artefact\n"
	checkTree(t, map[string]string{"BUCK": source, "TARGETS": source, "BUCK.v2": source})
	var want string
	for _, name := range []string{"BUCK", "TARGETS", "BUCK.v2"} {
		var stdout, stderr bytes.Buffer
		RunWithIO(context.Background(), []string{"--dialect=buck2", name}, nil, &stdout, &stderr)
		got := strings.ReplaceAll(stdout.String(), name+":", "")
		if want == "" {
			want = got
		}
		if got != want || strings.Contains(got, "cxx_library") || !strings.Contains(got, "error: undefined: Artefact") || stderr.Len() != 0 {
			t.Errorf("%s: %s%s, want as for BUCK: %s", name, got, stderr.String(), want)
		}
	}
}

func TestDialectFlagNote(t *testing.T) {
	checkTree(t, map[string]string{"MODULE.bazel": "", "BUCK": "", "a.bzl": ""})
	for args, want := range map[string]string{
		"--dialect=buck2 a.bzl MODULE.bazel": "skycheck: note: --dialect=buck2 does not apply to MODULE.bazel: ",
		"--dialect=buck2 BUCK a.bzl .":       "",
		"--dialect=buck2 *.bazel":            "",
		"MODULE.bazel":                       "",
	} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), strings.Fields(args), nil, &stdout, &stderr); code != exitOK || !strings.HasPrefix(stderr.String(), want) || (want == "") != (stderr.Len() == 0) {
			t.Errorf("%s: code %d, stderr %q, want %q", args, code, stderr.String(), want)
		}
	}
}

// The note names what decided, here the dialect file.
func TestDialectFlagNoteForClaimedFile(t *testing.T) {
	checkTree(t, map[string]string{
		"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
		"d.pyi":    "dialect(name = \"deploy\", files = [\"BUCK\"])\n",
		"BUCK":     "",
	})
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--dialect=buck2", "BUCK"}, nil, &stdout, &stderr)
	want := "skycheck: note: --dialect=buck2 does not apply to BUCK: "
	if got := stderr.String(); code != exitOK || !strings.HasPrefix(got, want) || !strings.Contains(got, "d.pyi already says what it is") {
		t.Errorf("code %d, stderr %q", code, got)
	}
}

// The names of skytest and of the configuration stay in place, and files of one
// host keep it.
func TestDialectKeepsFilesOfOneHost(t *testing.T) {
	files := map[string]string{
		"MODULE.bazel": "module(name = \"m\")\n",
		"BUCK":         "cxx_library(name = str(read_config(\"a\", \"b\")))\n",
		"a_test.star":  "def test_a():\n    assert.eq(chr(65), \"A\")\n",
		"config.sky":   "def configure():\n    return {\"test\": {\"prefix\": chr(116)}}\n",
	}
	for _, dialect := range []string{"bazel", "buck2", "starlark"} {
		if got := checkTree(t, files, "--dialect="+dialect); len(got) != 0 {
			t.Errorf("%s: %q", dialect, got)
		}
	}
}

// skycheck reads no standard input, and a dialect does not change that.
func TestDialectAndStandardInput(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG", "")
	for _, args := range [][]string{{"-"}, {"--dialect=buck2", "-"}, {"--dialect=buck2"}} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), args, strings.NewReader("x = attrs\n"), &stdout, &stderr); code != exitError || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("%v: code=%d stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestDialectErrors(t *testing.T) {
	const names = "(expected bazel, buck2, starlark)"
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	for name, content := range map[string]string{"a.bzl": "x = 1\n", "sky.toml": "[[dialect.rules]]\npaths = [\"a\"]\nuse = \"tilt\"\n"} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for arg, want := range map[string]string{
		"--dialect=BUCK": `unknown dialect "BUCK" ` + names,
		"--dialect=":     `unknown dialect "" ` + names,
		"--quiet":        `sky.toml: dialect.rules[0].use: unknown dialect "tilt" ` + names,
	} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), []string{arg, "a.bzl"}, nil, &stdout, &stderr); code != exitError || stdout.Len() != 0 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%s: code=%d stdout=%s stderr=%s, want %s", arg, code, stdout.String(), stderr.String(), want)
		}
	}
}
