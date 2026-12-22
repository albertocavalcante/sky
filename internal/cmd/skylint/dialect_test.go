package skylint

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		{"nothing said", nil, nil, "", map[string]bool{"a.bzl": true, "third_party/bazel/a.bzl": true}},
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
	for _, args := range [][]string{{"--dialect=buck", "a.bzl"}, {"--dialect=", "a.bzl"}, {"a.bzl"}, {"--dialect=buck2", "a.bzl"}} {
		if code, stdout, stderr := lint(args...); code != exitError || stdout != "" || !strings.Contains(stderr, names) {
			t.Errorf("%v: code=%d stdout=%s stderr=%s", args, code, stdout, stderr)
		}
	}
	if _, _, stderr := lint("a.bzl"); !strings.Contains(stderr, "sky.toml: dialect.default") {
		t.Errorf("the error does not say where the name is: %s", stderr)
	}
}
