package skycheck

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// deployFile describes a host that Sky has never heard of.
const deployFile = `dialect(name = "deploy", files = ["Deployfile", "*.deploy"], syntax = ["top_level_control", "no_set"])

def service(name: str, port: int = 80): ...

env: Env

class Env:
    region: str
`

const deployUse = `if env.region == "eu":
    service("web")
servce("db")
print(env.regoin, set([1]))
`

var deployFindings = []string{
	`: error undefined undefined: servce (did you mean service?)`,
	`: error undefined undefined: env.regoin (did you mean env.region?)`,
	`: error undefined undefined: set`,
}

func ofFile(name string) []string {
	var want []string
	for _, finding := range deployFindings {
		want = append(want, name+finding)
	}
	return want
}

func sorted(s []string) []string { return slices.Sorted(slices.Values(s)) }

func TestDialectFileInConfig(t *testing.T) {
	files := map[string]string{
		"sky/deploy.pyi": deployFile, "Deployfile": deployUse, "sub/a.deploy": deployUse,
		"b.star":   deployUse,
		"sky.toml": "[dialect]\ndefinitions = [\"sky/deploy.pyi\"]\n[[dialect.rules]]\npaths = [\"b.star\"]\nuse = \"deploy\"\n",
	}
	want := sorted(slices.Concat(ofFile("Deployfile"), ofFile("sub/a.deploy"), ofFile("b.star")))
	if got := sorted(checkTree(t, files)); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A dialect file can take the names of Buck2's build files, in a Buck2 project too. The
// result is the same for a directory and for files that the user names.
func TestDialectFileClaimsBuck2Names(t *testing.T) {
	files := map[string]string{
		"deploy.pyi": strings.Replace(deployFile, `"*.deploy"`, `"BUCK", "PACKAGE"`, 1), ".buckconfig": "",
		"BUCK": deployUse, "PACKAGE": deployUse, "p/BUCK_TREE": "",
		"sky.toml": "[dialect]\ndefinitions = [\"deploy.pyi\"]\n",
	}
	want := sorted(slices.Concat(ofFile("BUCK"), ofFile("PACKAGE")))
	for _, args := range [][]string{nil, {"--dialect=buck2"}, {"--dialect=deploy"}, {"--dialect=./deploy.pyi"}} {
		if got := sorted(checkTree(t, files, args...)); !slices.Equal(got, want) {
			t.Errorf("%q:\ngot  %q\nwant %q", args, got, want)
		}
	}
	for _, name := range []string{"BUCK", "PACKAGE"} {
		var out, errOut bytes.Buffer
		RunWithIO(context.Background(), []string{name}, nil, &out, &errOut)
		if !strings.Contains(out.String(), "undefined: servce") || strings.Count(out.String(), name+":") != len(deployFindings) || errOut.Len() != 0 {
			t.Errorf("%s: %s%s", name, out.String(), errOut.String())
		}
	}
}

func TestDialectFileInFlag(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "deploy.pyi")
	if err := os.WriteFile(outside, []byte(deployFile), 0o600); err != nil {
		t.Fatal(err)
	}
	// In a directory the patterns decide, so files of Bazel keep their names.
	files := map[string]string{"sub/a.deploy": deployUse, "BUILD": "cc_library(name = \"a\")\n", "b.bzl": "r = rule(implementation = None)\n"}
	want := sorted(ofFile("sub/a.deploy"))
	if got := sorted(checkTree(t, files, "--dialect="+outside)); !slices.Equal(got, want) {
		t.Errorf("path: got  %q\nwant %q", got, want)
	}
	// Without the file, sky does not look at *.deploy, and a name from the table works.
	if got := checkTree(t, files); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "a.deploy") }) {
		t.Errorf("without the file: %q", got)
	}
	files["deploy.pyi"], files["sky.toml"] = deployFile, "[dialect]\ndefinitions = [\"deploy.pyi\"]\n"
	if got := sorted(checkTree(t, files, "--dialect=deploy")); !slices.Equal(got, want) {
		t.Errorf("name: got  %q\nwant %q", got, want)
	}
	// A file that the user names always gets the dialect.
	for _, flag := range []string{"--dialect=" + outside, "--dialect=deploy"} {
		var stdout, stderr bytes.Buffer
		RunWithIO(context.Background(), []string{flag, ".", "BUILD"}, nil, &stdout, &stderr)
		if out := stdout.String(); !strings.Contains(out, "undefined: cc_library") || strings.Contains(out, "undefined: rule") {
			t.Errorf("%s: %s%s", flag, out, stderr.String())
		}
	}
}

// A probable mistake in a dialect file is shown and does not change the result.
func TestDialectFileWarnings(t *testing.T) {
	checkTree(t, map[string]string{"d.pyi": "dialect(name = \"d\", files = [\"MODULE.bazel\"])\nclass Env: ...", "a.star": "x = 1\n"})
	for _, tt := range []struct {
		args string
		want int
	}{{"--dialect=./d.pyi", 2}, {"--quiet --dialect=./d.pyi", 0}, {"--warnings-as-errors --dialect=./d.pyi", 2}} {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), append(strings.Fields(tt.args), "a.star"), nil, &stdout, &stderr)
		if got := strings.Count(stderr.String(), "skycheck: warning: ./d.pyi:"); code != exitOK || got != tt.want {
			t.Errorf("%s: code %d, stderr %q", tt.args, code, stderr.String())
		}
	}
}

// A valid file of a host with loose rules has no finding, and as plain Starlark it has
// one for each rule that it breaks.
func TestDialectFileAllowsSyntax(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "dialects", "tilt.pyi"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"tilt.pyi": string(data), "Tiltfile": `names = ["a"]
names = names + ["b"]
for name in names:
    if name != "a":
        docker_build(name, ".")
def drain(n):
    while n > 0:
        n -= 1
    return set([n])
print(drain(3))
local_resource("web", serve_cmd="serve")
while names:
    names.pop()
`}
	got := strings.Join(checkTree(t, files), "\n")
	for _, want := range []string{"cannot reassign global names", "for loop not within a function", "while loop not within a function", "undefined: docker_build", "does not support while loops"} {
		if !strings.Contains(got, want) {
			t.Errorf("plain Starlark: no %q in\n%s", want, got)
		}
	}
	files["sky.toml"] = "[dialect]\ndefinitions = [\"tilt.pyi\"]\n"
	if got := checkTree(t, files); len(got) != 0 {
		t.Errorf("with the dialect: %q", got)
	}
}

func TestDialectFileErrors(t *testing.T) {
	checkTree(t, map[string]string{"bad.pyi": "dialect(name = \"a\")\nx = 1\n", "a.star": ""})
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--dialect=./bad.pyi", "a.star"}, nil, &stdout, &stderr)
	if code != exitError || stdout.Len() != 0 || !strings.Contains(stderr.String(), "./bad.pyi:2:1: expected x: type") {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}
