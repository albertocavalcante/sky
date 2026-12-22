package skydoc

import (
	"strings"
	"testing"
)

// deploy is a dialect file, which describes a host. Its dialect has no type
// annotations: a dialect file cannot say that a host accepts that extension.
const deploy = `dialect(name = "deploy", files = ["*.bzl"])

def service(name): ...
`

const (
	plain    = "def f(x):\n    pass\n"
	typedOne = "def f(x: int):\n    pass\n"
)

func TestDialectFileByFlag(t *testing.T) {
	files := map[string]string{"my.pyi": deploy, "a.bzl": plain, "t.bzl": typedOne}
	out, errOut, code := docOf(t, files, "--dialect=my.pyi", "a.bzl")
	if code != 0 || errOut != "" || !strings.Contains(out, "def f(x)") {
		t.Errorf("plain: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	_, errOut, code = docOf(t, files, "--dialect=my.pyi", "t.bzl")
	if code != 1 || !strings.Contains(errOut, "type annotations are not allowed in the deploy dialect") {
		t.Errorf("typed: exit %d, stderr %q", code, errOut)
	}
	// A flag is checked even if nothing in the file depends on it.
	for _, flag := range []string{"--dialect=tilt", "--dialect=missing.pyi"} {
		if out, errOut, code := docOf(t, files, flag, "a.bzl"); code != 1 || out != "" || errOut == "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", flag, code, out, errOut)
		}
	}
}

// A dialect file of the project claims files by their names, and a sky.toml rule
// can give a file to it. Either way, the file is no longer Bazel's.
func TestDialectFileOfProject(t *testing.T) {
	for name, config := range map[string]string{
		"claim": "[dialect]\ndefinitions = [\"my.pyi\"]\n",
		"rule":  "[dialect]\ndefinitions = [\"other.pyi\"]\n[[dialect.rules]]\npaths = [\"t.bzl\"]\nuse = \"other\"\n",
	} {
		files := map[string]string{
			"my.pyi": deploy, "other.pyi": `dialect(name = "other")`, "t.bzl": typedOne, "sky.toml": config,
		}
		want := map[string]string{"claim": "the deploy dialect", "rule": "the other dialect"}[name]
		_, errOut, code := docOf(t, files, "t.bzl")
		if code != 1 || !strings.Contains(errOut, "type annotations are not allowed in "+want) {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
		// A dialect that the user names instead of a path needs the table too.
		flag := "--dialect=" + strings.Fields(want)[1]
		_, errOut, code = docOf(t, files, flag, "t.bzl")
		if code != 1 || !strings.Contains(errOut, "not allowed in "+want) {
			t.Errorf("%s %s: exit %d, stderr %q", name, flag, code, errOut)
		}
	}
}

func TestDialectFileWarning(t *testing.T) {
	files := map[string]string{
		"d.pyi": "dialect(name = \"d\", files = [\"MODULE.bazel\"])\n", "a.bzl": plain,
	}
	out, errOut, code := docOf(t, files, "--dialect=./d.pyi", "a.bzl")
	if code != 0 || !strings.Contains(out, "def f(x)") || !strings.HasPrefix(errOut, "skydoc: warning: ./d.pyi:") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
