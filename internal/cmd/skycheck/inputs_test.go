package skycheck

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runIn(t *testing.T, files map[string]string, args ...string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	var out bytes.Buffer
	code := RunWithIO(context.Background(), args, nil, &out, &out)
	return code, out.String()
}

func TestExtraExtensions(t *testing.T) {
	files := map[string]string{"d/a.inc": "print(nope)\n", "d/b.tmpl.bzl": "x = (\n"}
	code, out := runIn(t, files, "d")
	if strings.Contains(out, "nope") {
		t.Fatalf("without --ext: exit %d:\n%s", code, out)
	}
	for _, value := range []string{"inc", ".inc", "bzl,other,.inc"} {
		code, out = runIn(t, files, "--ext", value, "d")
		if code != exitError || !strings.Contains(out, "nope") || strings.Contains(out, "b.tmpl.bzl") {
			t.Errorf("--ext %s: exit %d:\n%s", value, code, out)
		}
	}
	for _, value := range []string{"", ".", "a/b", "inc,"} {
		if code, out = runIn(t, files, "--ext", value, "d"); code != exitError || !strings.Contains(out, "invalid extension") {
			t.Errorf("--ext %q: exit %d:\n%s", value, code, out)
		}
	}
}

func TestExplicitNonStarlarkFileIsIgnored(t *testing.T) {
	files := map[string]string{"notes.txt": "hello world\n", "ok.star": "x = 1\n"}
	code, out := runIn(t, files, "notes.txt")
	if code != exitOK || !strings.Contains(out, `"notes.txt" was ignored`) {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	code, out = runIn(t, files, "notes.txt", "ok.star")
	if code != exitOK || !strings.Contains(out, "Checked 1 file(s)") {
		t.Errorf("mixed: exit %d:\n%s", code, out)
	}
	code, out = runIn(t, files, "--quiet", "notes.txt")
	if code != exitOK || strings.Contains(out, "ignored") {
		t.Errorf("--quiet: exit %d:\n%s", code, out)
	}
	// --ext says the file is Starlark after all.
	if code, out = runIn(t, files, "--ext=txt", "notes.txt"); code != exitError {
		t.Errorf("--ext=txt: exit %d:\n%s", code, out)
	}
	// A name that does not tell, and a Starlark file, are still checked.
	for _, name := range []string{"script", "a.inc", "a.py", "x.tmpl.bzl"} {
		code, out = runIn(t, map[string]string{name: "x = (\n"}, name)
		if code != exitError {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}

// A name or the user can say that a file with such an extension is Starlark.
func TestNamedFileThatADialectHasIsChecked(t *testing.T) {
	for _, name := range []string{"BUILD.yaml", "BUILD.sh"} {
		if code, out := runIn(t, map[string]string{name: "nope()\n"}, name); strings.Contains(out, "ignored") || code == exitOK {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
	files := map[string]string{"a.txt": "x = (\n"}
	if code, out := runIn(t, files, "--dialect=bazel", "a.txt"); code != exitError {
		t.Errorf("--dialect: exit %d:\n%s", code, out)
	}
	files["sky.toml"] = "[dialect]\nrules = [{ paths = [\"*.txt\"], use = \"bazel\" }]\n"
	if code, out := runIn(t, files, "a.txt"); code != exitError || strings.Contains(out, "ignored") {
		t.Errorf("dialect rule: exit %d:\n%s", code, out)
	}
}

// A project with the markers of Bazel and of Buck2 does not say which host a
// .bzl file is for, and Buck2 loads other files than .bzl ones.
func TestNoBazelLoadRuleForAGuessedHost(t *testing.T) {
	files := map[string]string{"MODULE.bazel": "", ".buckconfig": "", "BUILD": "", "x.star": "y = 1\n", "a.bzl": "load(':x.star', 'y')\nprint(y)\n"}
	if code, out := runIn(t, files, "a.bzl"); code != exitOK {
		t.Errorf("both markers: exit %d:\n%s", code, out)
	}
	if code, out := runIn(t, files, "--dialect=bazel", "a.bzl"); code != exitError {
		t.Errorf("--dialect=bazel: exit %d:\n%s", code, out)
	}
}
