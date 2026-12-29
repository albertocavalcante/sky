package skylint

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestProjectChecks(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{".git", "lint"} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("BUILD", "go_test(name = \"a\")\n")
	write("lint/acme.star", `
def test_tags(ctx, file):
    print("ran on " + file.path)
    for call in file.calls("*_test"):
        if call.surely_lacks("tags"):
            ctx.report(call, "add tags")
`)
	const declaration = "[[lint.check]]\nid = \"acme/test-tags\"\nfile = \"lint/acme.star\"\nfunction = \"test_tags\"\n"
	write("sky.toml", declaration+"severity = \"error\"\n")
	lint := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(t.Context(), append([]string{"--format=compact"}, args...), nil, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}

	code, out, errs := lint("--plugins", "BUILD")
	if code == 0 || !strings.Contains(out, "add tags") || !strings.Contains(out, "acme/test-tags") || !strings.Contains(errs, "ran on BUILD") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errs)
	}
	// Checks run without a flag.
	if _, out, _ := lint("BUILD"); !strings.Contains(out, "add tags") {
		t.Fatalf("no flag: stdout %q", out)
	}
	// With --plugins=false nothing of the project runs, and the user is told.
	code, out, errs = lint("--plugins=false", "BUILD")
	if strings.Contains(out, "add tags") || strings.Contains(errs, "ran on") || !strings.Contains(errs, "did not run") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errs)
	}
	if _, out, _ := lint("--plugins", "--disable=acme/*", "BUILD"); strings.Contains(out, "add tags") {
		t.Fatalf("disabled: %q", out)
	}
	if _, out, errs := lint("--explain=acme/test-tags"); !strings.Contains(out, "add tags") && !strings.Contains(out, "test_tags") || strings.Contains(errs, "ran on") {
		t.Fatalf("explain: stdout %q, stderr %q", out, errs)
	}
	write("BUILD", "go_test(name = \"a\")  # skylint: disable=acme/test-tags\n")
	if _, out, errs := lint("--plugins", "BUILD"); strings.Contains(out, "add tags") {
		t.Fatalf("suppressed: stdout %q, stderr %q", out, errs)
	}

	// A check that is off is not loaded.
	write("BUILD", "go_test(name = \"a\")\n")
	write("lint/acme.star", "fail(\"loaded\")\n")
	for _, args := range [][]string{{"--plugins", "--disable=acme/*"}, {"--plugins", "--disable=check"}, {"--disable=acme/test-tags"}} {
		if code, out, errs := lint(append(args, "BUILD")...); code != 0 || strings.Contains(out+errs, "loaded") || strings.Contains(errs, "did not run") {
			t.Fatalf("%v: code %d, stdout %q, stderr %q", args, code, out, errs)
		}
	}

	// A check that cannot run is an error.
	write("lint/acme.star", "def test_tags(ctx, file):\n    fail(\"broken\")\n")
	if code, out, errs := lint("--plugins", "BUILD"); code != exitError || !strings.Contains(out+errs, "broken") {
		t.Fatalf("broken check: code %d, stdout %q, stderr %q", code, out, errs)
	}
	write("sky.toml", strings.ReplaceAll(declaration, "test_tags\"", "other\""))
	if code, _, errs := lint("--plugins", "BUILD"); code != exitError || !strings.Contains(errs, "no function") {
		t.Fatalf("no function: code %d, stderr %q", code, errs)
	}

	write("sky.toml", declaration)
	write(".skylint.json", "{}")
	if code, _, errs := lint("BUILD"); code != exitError || !strings.Contains(errs, "checks") {
		t.Fatalf("shadowed: code %d, stderr %q", code, errs)
	}
}

func TestPrintableDropsControlCharacters(t *testing.T) {
	if got := printable("a\x1b[2J\rb\n\tc\u009b"); got != "a[2Jb\n\tc" {
		t.Errorf("printable gave %q", got)
	}
}
