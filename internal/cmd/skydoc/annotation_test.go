package skydoc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// typed has every place where Bazel and Buck2 both allow a type annotation.
const typed = `def f(x: int = 1, *args: str, y: list[
        str  # a comment
    ], **kwargs: dict[str, typing.Any]) -> None:
    """Doc."""

LIMIT: int = 10

def g(x):
    """No types."""
`

// docOf runs skydoc in a directory with the given files.
func docOf(t *testing.T, files map[string]string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	t.Chdir(t.TempDir())
	for name, content := range files {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	code = RunWithIO(context.Background(), args, nil, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestTypeAnnotationsInMarkdown(t *testing.T) {
	const signature = "def f(x: int = 1, *args: str, y: list[str], **kwargs: dict[str, typing.Any]) -> None\n"
	for name, c := range map[string]struct {
		files map[string]string
		args  []string
	}{
		"bazel by name":   {map[string]string{"t.bzl": typed}, []string{"t.bzl"}},
		"buck2 by marker": {map[string]string{"t.bzl": typed, ".buckconfig": ""}, []string{"t.bzl"}},
		"buck2 by flag":   {map[string]string{"t.star": typed}, []string{"--dialect=buck2", "t.star"}},
		"by sky.toml":     {map[string]string{"t.star": typed, "sky.toml": "[dialect]\ndefault = \"bazel\"\n"}, []string{"t.star"}},
	} {
		out, errOut, code := docOf(t, c.files, c.args...)
		if code != 0 || errOut != "" {
			t.Errorf("%s: exit %d: %s", name, code, errOut)
			continue
		}
		for _, want := range []string{signature, "def g(x)\n", "LIMIT: int = 10\n"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in:\n%s", name, want, out)
			}
		}
	}
}

func TestTypeAnnotationsInJSON(t *testing.T) {
	out, errOut, code := docOf(t, map[string]string{"t.bzl": typed}, "-format=json", "t.bzl")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var doc struct {
		Functions []struct {
			Name, ReturnType string
			Params           []struct{ Name, Default, Type string }
		}
		Globals []struct{ Name, Value, Type string }
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	f := doc.Functions[0]
	var got []string
	for _, p := range f.Params {
		got = append(got, p.Name+"|"+p.Type+"|"+p.Default)
	}
	want := "x|int|1 *args|str| y|list[str]| **kwargs|dict[str, typing.Any]|"
	if strings.Join(got, " ") != want || f.ReturnType != "None" {
		t.Errorf("params %q returning %q", got, f.ReturnType)
	}
	if g := doc.Globals[0]; g.Name != "LIMIT" || g.Type != "int" || g.Value != "10" {
		t.Errorf("global %+v", g)
	}
	// A function without annotations has no new keys.
	_, untyped, _ := strings.Cut(out, `"Name": "g"`)
	untyped, _, _ = strings.Cut(untyped, `"Globals"`)
	if strings.Contains(untyped, "Type") {
		t.Errorf("new keys without annotations:\n%s", untyped)
	}
}

func TestTypeAnnotationsFollowTheDialect(t *testing.T) {
	// Bazel takes any expression for a type, and has type parameters,
	// declarations and type statements. Buck2 does not.
	const bazelOnly = "def f[T](x: T, y: \"int\") -> T:\n    \"\"\"Doc.\"\"\"\n\nV: str\nV = \"a\"\nW: int\ntype N = int\n"
	out, errOut, code := docOf(t, map[string]string{"t.bzl": bazelOnly}, "t.bzl")
	if code != 0 {
		t.Fatalf("bazel: exit %d: %s", code, errOut)
	}
	for _, want := range []string{"def f[T](x: T, y: \"int\") -> T\n", "V: str = \"a\"\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("bazel: no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "`W`") || strings.Contains(out, "`N`") {
		t.Errorf("bazel: a declaration without a value is listed:\n%s", out)
	}

	for name, c := range map[string]struct {
		files map[string]string
		args  []string
		want  string
	}{
		"buck2 refuses a string": {
			map[string]string{"t.bzl": "def f(y: \"int\"):\n    pass\n", ".buckconfig": ""},
			[]string{"t.bzl"}, "t.bzl:1:10: a string is not allowed in a type annotation",
		},
		"plain Starlark has none": {
			map[string]string{"t.star": typed}, []string{"t.star"},
			"type annotations are not allowed in the starlark dialect (bazel and buck2 allow them: use --dialect or the [dialect] config)",
		},
		"BUILD files have none": {
			map[string]string{"BUILD.bazel": "x: int = 1\n"}, []string{"BUILD.bazel"},
			"type annotations are not allowed in BUILD files of the bazel dialect",
		},
		"a syntax error stays one": {
			map[string]string{"t.bzl": "def f(x: int):\n    return (\n"}, []string{"t.bzl"}, "t.bzl:3:",
		},
		"an unknown dialect": {map[string]string{"t.bzl": ""}, []string{"--dialect=tilt", "t.bzl"}, "unknown dialect"},
	} {
		out, errOut, code := docOf(t, c.files, c.args...)
		if code == 0 || out != "" || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", name, code, out, errOut)
		}
	}
}

// The "..." in the type of a cast is Bazel's too, although it is the only syntax
// in the file that standard Starlark does not have.
func TestCastWithDots(t *testing.T) {
	const src = "X = cast(tuple[int, ...], 1)\n\ndef f(y = cast(tuple[str, ...], ())):\n    pass\n"
	out, errOut, code := docOf(t, map[string]string{"t.bzl": src}, "t.bzl")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"X = cast(tuple[(int, ...)], 1)\n", "def f(y=cast(tuple[(str, ...)], ()))\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if _, errOut, code := docOf(t, map[string]string{"t.star": src}, "t.star"); code != 1 || !strings.Contains(errOut, "t.star:1:") {
		t.Errorf("plain Starlark: exit %d: %s", code, errOut)
	}
}

// Only an annotation needs a dialect, so a config that cannot be read stops no
// other file.
func TestBrokenConfigMattersOnlyForAnnotations(t *testing.T) {
	files := map[string]string{"sky.toml": "[dialect\n", "a.bzl": "def f(x):\n    pass\n", "b.bzl": typed}
	if _, errOut, code := docOf(t, files, "a.bzl"); code != 0 {
		t.Errorf("without annotations: exit %d: %s", code, errOut)
	}
	if _, errOut, code := docOf(t, files, "b.bzl"); code != 1 || !strings.Contains(errOut, "config") {
		t.Errorf("with annotations: exit %d: %s", code, errOut)
	}
	files["c.bzl"] = "X = cast(tuple[int, ...], 1)\n"
	if _, errOut, code := docOf(t, files, "c.bzl"); code != 1 || !strings.Contains(errOut, "config") {
		t.Errorf("with a cast: exit %d: %s", code, errOut)
	}
	if _, errOut, code := docOf(t, files, "--dialect=bazel", "b.bzl"); code != 0 {
		t.Errorf("with --dialect: exit %d: %s", code, errOut)
	}
}
