//go:build sky_no_lint_checks

package skylint

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestChecksUnavailable(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	if err := os.WriteFile("sky.toml", []byte("[[lint.check]]\nid = \"acme/test\"\nfile = \"check.star\"\nfunction = \"check\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("check.star", []byte("fail(\"executed\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("BUILD", []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"BUILD"}, {"--disable=acme/test", "BUILD"}, {"--plugins=false", "BUILD"}, {"--test", "BUILD"}, {"--list-rules"}, {"--list-categories"}, {"--explain=acme/test"}} {
		var out, errs bytes.Buffer
		code := RunWithIO(t.Context(), args, nil, &out, &errs)
		if !strings.Contains(errs.String(), "lint.check") || !strings.Contains(errs.String(), "not supported") || strings.Contains(out.String()+errs.String(), "executed") {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, out.String(), errs.String())
		}
		if code != exitError {
			t.Errorf("%v: code %d, want %d", args, code, exitError)
		}
	}
}

func TestWithoutChecksKeepsPolicies(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("BUILD", "genrule(name = \"a\")\ngo_test(name = \"b\")\n")
	var out, errs bytes.Buffer
	if code := RunWithIO(t.Context(), []string{"--list-rules"}, nil, &out, &errs); code != exitOK {
		t.Fatalf("ordinary listing: %d %s", code, errs.String())
	}
	for _, args := range [][]string{{"--plugins", "BUILD"}, {"--fix", "--fix-checks", "BUILD"}} {
		out.Reset()
		errs.Reset()
		if code := RunWithIO(t.Context(), args, nil, &out, &errs); code != exitError || !strings.Contains(errs.String(), "not supported") {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, out.String(), errs.String())
		}
	}
	write("sky.toml", `[[lint.ban]]
id = "acme/no-genrule"
call = "genrule"
message = "avoid genrule"

[[lint.require]]
id = "acme/tags"
call = "go_test"
args = ["tags"]
`)
	out.Reset()
	errs.Reset()
	code := RunWithIO(t.Context(), []string{"--format=compact", "BUILD"}, nil, &out, &errs)
	if code != exitWarning || !strings.Contains(out.String(), "acme/no-genrule") || !strings.Contains(out.String(), "acme/tags") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errs.String())
	}
}

func TestWithoutChecksHelp(t *testing.T) {
	var out, errs bytes.Buffer
	code := RunWithIO(t.Context(), []string{"--help"}, nil, &out, &errs)
	if code != exitOK || strings.Count(errs.String(), "executable project checks are unavailable") != 2 || strings.Contains(errs.String(), "--plugins=false skips") {
		t.Errorf("help: code %d, stdout %q, stderr %q", code, out.String(), errs.String())
	}
}
