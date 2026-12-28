package skylint

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestProjectPolicies(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	t.Chdir(dir)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(".git", 0o755); err != nil {
		t.Fatal(err)
	}
	write("BUILD", "genrule(name = \"a\", cmd = \"true\", outs = [\"a\"])\n")
	lint := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(t.Context(), args, nil, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	const ban = "[[lint.ban]]\nid = \"acme/no-genrule\"\ncall = \"genrule\"\nmessage = \"Use acme_genrule.\"\n"

	write("sky.toml", ban)
	if code, out, errs := lint("--format=compact", "BUILD"); code == 0 || !strings.Contains(out, "Use acme_genrule.") || !strings.Contains(out, "acme/no-genrule") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errs)
	}
	if code, out, errs := lint("--disable=acme/*", "BUILD"); strings.Contains(out, "acme_genrule") {
		t.Fatalf("disabled: code %d, stdout %q, stderr %q", code, out, errs)
	}
	if _, out, errs := lint("--explain=acme/no-genrule"); !strings.Contains(out, "do not call genrule") {
		t.Fatalf("explain: stdout %q, stderr %q", out, errs)
	}

	// config.sky states the same data.
	if err := os.Remove("sky.toml"); err != nil {
		t.Fatal(err)
	}
	write("config.sky", "def configure():\n    return {\"lint\": {\"ban\": [{\"id\": \"acme/no-genrule\", \"call\": \"genrule\", \"message\": \"Use acme_genrule.\"}]}}\n")
	if code, out, errs := lint("BUILD"); !strings.Contains(out, "Use acme_genrule.") {
		t.Fatalf("config.sky: code %d, stdout %q, stderr %q", code, out, errs)
	}
	if err := os.Remove("config.sky"); err != nil {
		t.Fatal(err)
	}

	// A JSON file selects the rules, so it would drop the bans without a word.
	write("sky.toml", ban)
	write(".skylint.json", "{}")
	if code, _, errs := lint("BUILD"); code == 0 || !strings.Contains(errs, "turns off") {
		t.Fatalf("shadowed: code %d, stderr %q", code, errs)
	}
}
