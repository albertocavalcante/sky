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

	// A ban also means a loaded name, unless the project allows it.
	write("loaded.bzl", "load(\"//tools:defs.bzl\", \"genrule\")\n\ngenrule(name = \"a\")\n")
	if _, out, errs := lint("--format=compact", "loaded.bzl"); !strings.Contains(out, "loaded.bzl:3:1: warning: Use acme_genrule.") {
		t.Fatalf("loaded: stdout %q, stderr %q", out, errs)
	}
	write("sky.toml", ban+"allow_loaded = true\n")
	if _, out, errs := lint("--format=compact", "loaded.bzl", "BUILD"); strings.Contains(out, "loaded.bzl:3") || !strings.Contains(out, "BUILD:1:1") {
		t.Fatalf("allow_loaded: stdout %q, stderr %q", out, errs)
	}

	// config.sky states the same data.
	if err := os.Remove("sky.toml"); err != nil {
		t.Fatal(err)
	}
	write("config.sky", "def configure():\n    return {\"lint\": {\"ban\": [{\"id\": \"acme/no-genrule\", \"call\": \"genrule\", \"message\": \"Use acme_genrule.\", \"allow_loaded\": True}]}}\n")
	if code, out, errs := lint("--format=compact", "loaded.bzl", "BUILD"); strings.Contains(out, "loaded.bzl:3") || !strings.Contains(out, "BUILD:1:1: warning: Use acme_genrule.") {
		t.Fatalf("config.sky: code %d, stdout %q, stderr %q", code, out, errs)
	}
	write("config.sky", "def configure():\n    return {\"lint\": {\"ban\": [{\"id\": \"acme/no-genrule\", \"call\": \"genrule\", \"message\": \"m\", \"allow_loaded\": \"yes\"}]}}\n")
	if code, _, errs := lint("BUILD"); code == 0 || !strings.Contains(errs, "allow_loaded must be a bool, got string") {
		t.Fatalf("config.sky with a string: code %d, stderr %q", code, errs)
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

func TestProjectPolicyTextIsInert(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".git", 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("BUILD", "genrule(name = \"a\")\ngo_test(name = \"b\")\n")
	check := `[[lint.check]]
id = "acme/check"
file = "check.star"
function = "check"
doc = "ordinary \u001b[31mred \u202Etext ##[error] ##vso[task.logissue]"
`
	config := `[[lint.ban]]
id = "acme/ban"
call = "genrule"
message = "ordinary \u001b[31mred \u202Etext ##[error] ##vso[task.logissue]"

[[lint.ban]]
id = "acme/load"
load = "//:lib##[marker].bzl"
message = "ordinary \u001b[31mred \u202Etext ##[error] ##vso[task.logissue]"

[[lint.require]]
id = "acme/require"
call = "go_test"
args = ["tags"]
message = "ordinary \u001b[31mred \u202Etext ##[error] ##vso[task.logissue]"
`
	if checksAvailable {
		config = check + config
	}
	write("sky.toml", config)
	for _, args := range [][]string{
		{"--explain=acme/check"},
		{"--explain=acme/ban"},
		{"--explain=acme/require"},
		{"--explain=acme/load"},
		{"--list-rules"},
		{"--format=compact", "--plugins=false", "BUILD"},
	} {
		if !checksAvailable && args[0] == "--explain=acme/check" {
			continue
		}
		var out, errs bytes.Buffer
		RunWithIO(t.Context(), args, nil, &out, &errs)
		got := out.String()
		if !strings.Contains(got, "ordinary [31mred text ## [error] ## vso[task.logissue]") || strings.ContainsAny(got, "\x1b\u202e") || strings.Contains(got, "##[") || strings.Contains(got, "##vso[") {
			t.Errorf("%v: unsafe or missing text: stdout %q stderr %q", args, got, errs.String())
		}
		if (args[0] == "--explain=acme/load" || args[0] == "--list-rules") && !strings.Contains(got, "lib## [marker].bzl") {
			t.Errorf("%v: expected literal load description", args)
		}
		if args[0] == "--format=compact" && strings.Count(got, "ordinary [31mred text") != 2 {
			t.Errorf("both policy findings: %q", got)
		}
	}
}

func TestProjectCheckDocLeadingCommandIsInert(t *testing.T) {
	if !checksAvailable {
		t.Skip("requires executable lint checks")
	}
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".git", 0o755); err != nil {
		t.Fatal(err)
	}
	config := `[[lint.check]]
id = "acme/check"
file = "check.star"
function = "check"
doc = "  ::warning::keep inner::text"
`
	if err := os.WriteFile("sky.toml", []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	code := RunWithIO(t.Context(), []string{"--explain=acme/check"}, nil, &out, &errs)
	if code != 0 || !strings.Contains(out.String(), "| ::warning::keep inner::text") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errs.String())
	}
}

func TestExplicitJSONSelectsRulesForListings(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".git", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"clean.json": "{}",
		"BUILD":      "genrule(name = \"demo\", outs = [\"out\"], cmd = \"true\")\n",
		"sky.toml": `[[lint.ban]]
id = "acme/no-genrule"
call = "genrule"
message = "Use acme_genrule."

[[lint.check]]
id = "acme/check"
file = "missing.star"
function = "check"
`,
	} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, arg := range []string{"--list-rules", "--list-categories", "--explain=load", "BUILD"} {
		var out, errs bytes.Buffer
		code := RunWithIO(t.Context(), []string{"--config=clean.json", arg}, nil, &out, &errs)
		if code != exitOK || strings.Contains(out.String(), "acme/") || strings.Contains(errs.String(), "missing.star") {
			t.Errorf("%s: code %d, project rules visible %t, stderr %q", arg, code, strings.Contains(out.String(), "acme/"), errs.String())
		}
		if arg == "--list-categories" && (strings.Contains(out.String(), "  policy ") || strings.Contains(out.String(), "  check ")) {
			t.Errorf("unexpected project categories: %s", out.String())
		}
	}
	var out, errs bytes.Buffer
	if code := RunWithIO(t.Context(), []string{"--config=clean.json", "--explain=acme/no-genrule"}, nil, &out, &errs); code != exitError {
		t.Errorf("unselected rule: code %d, stdout %q, stderr %q", code, out.String(), errs.String())
	}
}
