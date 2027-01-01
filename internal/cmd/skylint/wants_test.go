//go:build !sky_no_lint_checks

package skylint

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestChecksAgainstWantComments(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{".git", "examples", "empty"} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("c.star", `
def tags(ctx, file):
    for call in file.calls("*_test"):
        if call.surely_lacks("tags"):
            name = call.arg("name")
            ctx.report(call, "add tags to %s" % (name.value if name else "?"))

def broken(ctx, file):
    fail("broken")
`)
	const config = `
[[lint.check]]
id = "acme/tags"
file = "c.star"
function = "tags"

[[lint.ban]]
id = "acme/no-genrule"
call = "genrule"
message = "Use acme_genrule."
`
	write("sky.toml", config)
	test := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(t.Context(), append([]string{"--plugins", "--test"}, args...), nil, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	check := func(source string, code int, contains ...string) {
		t.Helper()
		write("examples/BUILD", source)
		got, out, errs := test("examples")
		if got != code {
			t.Errorf("%q: code %d, want %d\nstdout %s\nstderr %s", source, got, code, out, errs)
		}
		for _, text := range contains {
			if !strings.Contains(out+errs, text) {
				t.Errorf("%q: no %q in\nstdout %s\nstderr %s", source, text, out, errs)
			}
		}
	}

	const ban = "genrule(name = \"g\")  # want acme/no-genrule\n"
	// Built-in rules do not run: these files have no module docstring and a print.
	check("print(1)\ngo_test(name = \"a\")  # want acme/tags \"add tags to a\"\ngo_test(name = \"b\", tags = [])\n"+ban,
		exitOK, "2 expectation(s) met")
	// A comment after an open parenthesis, and two findings on one line, where
	// the first would take the only pattern that fits the second.
	check("go_test(  # want acme/tags\n    name = \"a\",\n)\ngo_test(name = \"bc\"); go_test(name = \"b\")  # want acme/tags \"to b\" acme/tags \"to bc\"  # why\n"+ban,
		exitOK, "4 expectation(s) met")
	// A comment before a closing parenthesis, which a walk of the tree misses.
	check("go_test(  # want acme/tags\n)\n"+ban, exitOK, "2 expectation(s) met")
	check("go_test(  # want acme/tags\n    tags = [],\n)\n"+ban, exitWarning, "no finding for acme/tags")
	// A byte order mark, a comment that only talks about wanting, and a string.
	check("\ufeff# wanted: more\ns = '# want acme/tags'\ngo_test(name = \"a\")  # want acme/tags\n"+ban, exitOK, "2 expectation(s) met")

	check("go_test(name = \"a\")\n"+ban, exitWarning, "examples/BUILD:1: unexpected finding: add tags to a (acme/tags)")
	check("x = 1  # want acme/tags\n"+ban, exitWarning, "examples/BUILD:1: no finding for acme/tags")
	check("go_test(name = \"a\")  # want acme/tags \"other\"\n"+ban, exitWarning, "unexpected finding", `no finding for acme/tags "other"`)
	// The same expectation twice needs two findings, and one of them is met.
	write("examples/BUILD", "go_test(name = \"a\")  # want acme/tags acme/tags\n"+ban)
	if code, out, _ := test("examples"); code != exitWarning || strings.Contains(out, "no example has") {
		t.Errorf("twice: %d %s", code, out)
	}
	// Another rule on the line, or a pattern that is only in the rule's name,
	// does not count.
	check("go_test(name = \"a\")  # want acme/no-genrule\n"+ban, exitWarning, "unexpected finding")
	check("go_test(name = \"a\")  # want acme/tags \"acme\"\n"+ban, exitWarning, "unexpected finding")
	// A rule that no example expects anything of may report nothing at all.
	check(ban, exitWarning, "acme/tags: no example has a finding")
	check("x = 1\n", exitWarning, "acme/tags: no example", "acme/no-genrule: no example")

	// Mistakes must not pass.
	for comment, message := range map[string]string{
		`# want`:                      "names no rule",
		`# want # acme/tags`:          "names no rule",
		`# want "add tags"`:           "is not a rule",
		`# want: acme/tags`:           "is not a rule",
		`# want acme/tgs`:             "is not a rule",
		`# want acme/tags 'add'`:      "not '",
		`# want acme/tags ""`:         "empty or invalid",
		`# want acme/tags "("`:        "missing closing",
		`# want acme/tags "tags\("`:   "use `backquotes`",
		`# want acme/tags "add" tags`: "is not a rule",
		`# want acme.tags "add tags"`: "is not a rule",
		`# want to add more`:          "is not a rule",
	} {
		check("go_test(name = \"a\")  "+comment+"\n"+ban, exitError, "examples/BUILD:1:", message)
	}
	check("x = (\n", exitError)
	if code, _, errs := test("empty"); code != exitError || !strings.Contains(errs, "nothing was tested") {
		t.Errorf("empty: %d %s", code, errs)
	}
	// Each file has its own lines.
	write("examples/BUILD", ban)
	write("examples/other.bzl", "go_test(name = \"a\")  # want acme/tags\n")
	if code, out, errs := test("examples"); code != exitOK || !strings.Contains(errs, "2 expectation(s) met in 2") {
		t.Errorf("two files: %d %s %s", code, out, errs)
	}
	// Mistakes in several files, and what the checks print, come out in the order
	// of the files.
	write("print.star", "def tags(ctx, file):\n    print(file.path)\n")
	write("sky.toml", strings.Replace(config, "c.star", "print.star", 1))
	if err := os.Mkdir("many", 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 30 {
		write(fmt.Sprintf("many/f%02d.bzl", i), "x = 1  # want no/rule\n")
	}
	procs := runtime.GOMAXPROCS(4)
	_, _, errs := test("many")
	runtime.GOMAXPROCS(procs)
	for _, form := range []string{": many/f%02d.bzl\n", "many/f%02d.bzl:1: "} {
		last := -1
		for i := range 30 {
			at := strings.Index(errs, fmt.Sprintf(form, i))
			if at <= last {
				t.Fatalf("file %d is missing or out of order:\n%s", i, errs)
			}
			last = at
		}
	}
	write("sky.toml", config)
	// One rule alone: the expectations of the others are left out.
	if code, out, errs := test("--disable=all", "--enable=acme/tags", "examples"); code != exitOK || !strings.Contains(errs, "acme/no-genrule is off") {
		t.Errorf("one rule: %d %s %s", code, out, errs)
	}
	if code, _, errs := test("--disable=all", "examples"); code != exitError || !strings.Contains(errs, "is off") {
		t.Errorf("no rule on: %d %s", code, errs)
	}
	for _, args := range [][]string{{"--fix", "examples"}, {"--format=json", "examples"}} {
		if code, _, errs := test(args...); code != exitError || !strings.Contains(errs, "--test") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(t.Context(), []string{"--plugins=false", "--test", "examples"}, nil, &stdout, &stderr); code != exitError || !strings.Contains(stderr.String(), "--plugins") {
		t.Errorf("with --plugins=false: %d %s", code, stderr.String())
	}
	write("sky.toml", strings.Replace(config, `"tags"`, `"broken"`, 1))
	write("examples/BUILD", "x = 1  # want \"x\"\n")
	if code, out, errs := test("examples"); code != exitError || !strings.Contains(out+errs, "broken") {
		t.Errorf("a check that fails: %d %s %s", code, out, errs)
	}
	write("sky.toml", "")
	if code, _, errs := test("examples"); code != exitError || !strings.Contains(errs, "no rules of its own") {
		t.Errorf("no rules: %d %s", code, errs)
	}
}
