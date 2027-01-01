package skylint

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

func TestBaseline(t *testing.T) {
	if !checksAvailable {
		t.Skip("requires executable lint checks")
	}
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		t.Helper()
		data, err := os.ReadFile("lint.baseline.json")
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if err := os.Mkdir(".git", 0o755); err != nil {
		t.Fatal(err)
	}
	write("c.star", "def f(ctx, file):\n    for call in file.calls(\"cc_test\"):\n        ctx.report(call, \"old style\")\n")
	write("sky.toml", "[[lint.ban]]\nid = \"acme/no-genrule\"\ncall = \"genrule\"\nmessage = \"Use acme_genrule.\"\n\n[[lint.check]]\nid = \"acme/cc\"\nfile = \"c.star\"\nfunction = \"f\"\n")
	const genrule, ccTest = "genrule(name = \"g\")\n", "cc_test(name = \"c\")\n"
	write("a/BUILD", genrule+genrule+ccTest)
	write("b/BUILD", genrule)

	lint := func(args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		args = append([]string{"--format=compact", "--disable=all", "--enable=acme/*"}, args...)
		code := RunWithIO(t.Context(), args, nil, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	expect := func(name string, code int, args []string, contains ...string) (string, string) {
		t.Helper()
		got, out, errs := lint(args...)
		if got != code {
			t.Errorf("%s: code %d, want %d\nstdout %s\nstderr %s", name, got, code, out, errs)
		}
		for _, text := range contains {
			if !strings.Contains(out+errs, text) {
				t.Errorf("%s: no %q in\nstdout %s\nstderr %s", name, text, out, errs)
			}
		}
		return out, errs
	}
	writeBaseline := []string{"--plugins", "--write-baseline=lint.baseline.json"}
	check := []string{"--plugins", "--baseline=lint.baseline.json"}
	with := func(args []string, paths ...string) []string { return append(append([]string{}, args...), paths...) }

	expect("missing file", exitError, with(check, "a", "b"), "lint.baseline.json")
	expect("write", exitOK, with(writeBaseline, "a", "b"), "4 finding(s)")
	first := read()
	for entry, count := range map[string]int{`"a/BUILD","rule":"acme/cc"`: 1, `"a/BUILD","rule":"acme/no-genrule"`: 2, `"b/BUILD","rule":"acme/no-genrule"`: 1} {
		_, after, found := strings.Cut(first, "\n    {\"file\":"+entry+",\"seen\":[")
		hashes, _, _ := strings.Cut(after, "]")
		if !found || len(strings.Split(hashes, ",")) != count {
			t.Errorf("no line %s with %d hashes in\n%s", entry, count, first)
		}
	}
	if out, _ := expect("no growth", exitOK, with(check, "a", "b"), "4 finding(s) are in the baseline"); out != "" {
		t.Errorf("shown: %s", out)
	}

	// Growth shows the new findings, and only those, wherever they are.
	write("a/BUILD", "genrule(name = \"new\")\n"+genrule+genrule+ccTest)
	out, _ := expect("growth", exitWarning, with(check, "a", "b"), "a/BUILD: acme/no-genrule: 3 finding(s), 2 in the baseline")
	if strings.Count(out, "Use acme_genrule.") != 1 || !strings.Contains(out, "BUILD:1:") || strings.Contains(out, "old style") || strings.Contains(out, "b/BUILD") {
		t.Errorf("growth shows %s", out)
	}
	// A new finding on lines equal to old ones: as many show as are new.
	write("a/BUILD", genrule+genrule+genrule+ccTest)
	if out, _ := expect("equal lines", exitWarning, with(check, "a", "b")); strings.Count(out, "Use acme_genrule.") != 1 || !strings.Contains(out, "BUILD:3:") {
		t.Errorf("equal lines show %s", out)
	}
	// An edit of an old finding, without a new one, passes.
	write("a/BUILD", "genrule(name = \"renamed\")\n\n"+genrule+ccTest)
	expect("edit", exitOK, with(check, "a", "b"))
	// Fewer findings pass, and are pointed out.
	write("a/BUILD", genrule+ccTest)
	expect("fewer", exitOK, with(check, "a", "b"), "can be tightened")

	// A file that moved is new, however clean the run was before.
	write("c/BUILD", genrule)
	expect("new file", exitWarning, with(check, "a", "b", "c"), "c/BUILD")

	// The same from another directory and by other paths.
	write("a/BUILD", genrule+genrule+ccTest)
	t.Chdir("a")
	if code, out, errs := lint("--plugins", "--baseline=../lint.baseline.json", "BUILD", "../b/BUILD"); code != exitOK {
		t.Errorf("from a: %d %s %s", code, out, errs)
	}
	t.Chdir("..")

	// A rewrite of part of the project keeps the rest.
	expect("partial", exitOK, with(writeBaseline, "b"))
	if read() != first {
		t.Errorf("partial rewrite changed:\n%s", read())
	}
	// So does one that does not run the checks, or that has a rule off.
	expect("no plugins", exitOK, []string{"--plugins=false", "--write-baseline=lint.baseline.json", "a", "b"})
	if read() != first {
		t.Errorf("rewrite with --plugins=false changed:\n%s", read())
	}
	expect("rule off", exitOK, with(writeBaseline, "--disable=acme/no-genrule", "a", "b"))
	if read() != first {
		t.Errorf("rewrite with a rule off changed:\n%s", read())
	}
	// A run that fails writes nothing, so it accepts nothing either.
	write("a/BUILD", "genrule(\n")
	write("b/BUILD", genrule+genrule)
	expect("broken", exitError, with(writeBaseline, "a", "b"), "is not written")
	if read() != first {
		t.Errorf("rewrite of a failed run changed:\n%s", read())
	}
	expect("broken, checked", exitError, with(check, "a", "b"))
	write("b/BUILD", genrule)
	// Two paths to a file do not count it twice.
	write("a/BUILD", genrule+genrule+ccTest)
	if err := os.Symlink("a", "alias"); err == nil {
		expect("alias write", exitOK, with(writeBaseline, "a", "alias", "b"))
		if read() != first {
			t.Errorf("rewrite with an alias changed:\n%s", read())
		}
		expect("alias check", exitOK, with(check, "a", "alias", "b"))
		write("c.star", "def f(ctx, file):\n    fail(\"broken\")\n")
		out, errs := expect("failed alias check", exitError, with(check, "a", "alias", "b"), "rule acme/cc")
		if strings.Contains(out, "Use acme_genrule.") || strings.Contains(errs, "can be tightened") {
			t.Errorf("failed aliases counted twice or treated as resolved: stdout %q stderr %q", out, errs)
		}
		write("c.star", "def f(ctx, file):\n    for call in file.calls(\"cc_test\"):\n        ctx.report(call, \"old style\")\n")
		if err := os.Remove("alias"); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing that a bad merge or edit leaves is taken.
	const hash = "0123456789ab"
	entry := `{"file":"a/BUILD","rule":"acme/cc","seen":["` + hash + `"]}`
	for name, text := range map[string]string{
		"twice":      `{"version":1,"findings":[` + entry + "," + entry + `]}`,
		"after":      `{"version":1,"findings":[]} {}`,
		"no hashes":  `{"version":1,"findings":[{"file":"a/BUILD","rule":"acme/cc","seen":[]}]}`,
		"null hash":  `{"version":1,"findings":[{"file":"a/BUILD","rule":"acme/cc","seen":[null]}]}`,
		"outside":    `{"version":1,"findings":[{"file":"../x","rule":"acme/cc","seen":["` + hash + `"]}]}`,
		"seen twice": `{"version":1,"findings":[{"file":"a/BUILD","rule":"acme/cc","seen":["` + hash + `"],"Seen":["` + hash + `","` + hash + `"]}]}`,
		"other fold": `{"version":1,"findings":[` + entry + `],"finding\u017f":[]}`,
		"list twice": `{"version":1,"findings":[` + entry + `],"findings":[]}`,
		"merge mark": "<<<<<<< HEAD\n",
	} {
		write("bad.json", text)
		expect(name, exitError, []string{"--baseline=bad.json", "a"}, "bad.json")
	}
	// A rewrite takes what was fixed or deleted out, and says what it did.
	write("a/BUILD", genrule)
	if err := os.RemoveAll("b"); err != nil {
		t.Fatal(err)
	}
	expect("tighten", exitOK, with(writeBaseline, "a"), "1 finding(s)", "0 added, 3 removed")

	// A rule that does not apply to a file, such as under another dialect, has
	// not looked at it.
	write("x/defs.bzl", "A = 1\nA = 2\n")
	rebind := []string{"--enable=redefined-variable", "--write-baseline=x/b.json", "x/defs.bzl"}
	expect("bazel", exitOK, rebind, "1 finding(s)")
	expect("buck2", exitOK, append([]string{"--dialect=buck2"}, rebind...), "1 finding(s): 0 added, 0 removed")
	// What cannot work is refused.
	for _, args := range [][]string{
		{"--baseline=lint.baseline.json", "--write-baseline=x.json", "a"},
		{"--baseline=lint.baseline.json", "--fix", "a"},
		{"--baseline=lint.baseline.json", "--format=sarif", "a"},
		{"--write-baseline=lint.baseline.json", "--test", "--plugins", "a"},
		{"--baseline=a/BUILD", "a"},
		{"--write-baseline=sub/dir/x.json", "a"},
	} {
		if code, _, errs := lint(args...); code != exitError {
			t.Errorf("%v: code %d, stderr %s", args, code, errs)
		}
	}
	write("other/x.json", "{\"version\": 1, \"findings\": []}\n")
	expect("outside", exitError, []string{"--baseline=other/x.json", "a"}, "outside")
	write("x.json", "{\"version\": 2, \"findings\": []}\n")
	expect("version", exitError, []string{"--baseline=x.json", "a"}, "version")
}

func TestBaselineReadSkipsFailedMissingDirectory(t *testing.T) {
	dir := t.TempDir()
	b, err := openBaseline(filepath.Join(dir, "baseline.json"), true)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "missing", "BUILD")
	result := &linter.Result{Dialects: map[string]classifier.Classification{path: {}}, Errors: []linter.FileError{{Path: path, Err: errors.New("read failed")}}}
	if _, err := b.read(result, nil); err != nil {
		t.Fatal(err)
	}
}

func TestScopedPolicyBaseline(t *testing.T) {
	const config = `[[lint.ban]]
id = "team/old"
call = "old"
message = "Use new."
paths = ["services/**"]
`
	enterTree(t, map[string]string{
		"sky.toml":       config,
		"services/BUILD": "old()\n",
	})
	run := func(t *testing.T, want int, args ...string) string {
		t.Helper()
		code, out, errs := lint(append([]string{"--format=compact", "--disable=all", "--enable=team/*"}, args...)...)
		if code != want {
			t.Errorf("%v: code %d, want %d, stdout %q stderr %q", args, code, want, out, errs)
		}
		return out + errs
	}
	const write, check = "--write-baseline=lint.json", "--baseline=lint.json"
	run(t, exitOK, write, "services")
	writeTree(t, ".", map[string]string{"sky.toml": config + `exclude_paths = ["services"]`})
	if got := run(t, exitOK, check, "services"); strings.Contains(got, "can be tightened") {
		t.Errorf("excluded rule counted as resolved: %s", got)
	}
	run(t, exitOK, write, "services")
	writeTree(t, ".", map[string]string{"sky.toml": config})
	run(t, exitOK, check, "services")

	t.Run("directory alias", func(t *testing.T) {
		if err := os.Symlink("services", "alias"); err != nil {
			t.Skip(err)
		}
		writeTree(t, ".", map[string]string{"lint.json": `{"version":1,"findings":[]}`})
		// The first spelling alphabetically is outside this rule's scope.
		if got := run(t, exitWarning, check, "alias/BUILD", "services/BUILD"); strings.Count(got, "team/old") != 1 {
			t.Errorf("lost scoped finding: %s", got)
		}
		run(t, exitOK, write, "alias/BUILD", "services/BUILD")
		run(t, exitOK, check, "services")
	})
}
