package starcheck

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// lint runs the check "f" of checks.star on source, which is the file BUILD.
func lint(t *testing.T, checks, source string) ([]linter.Finding, error) {
	t.Helper()
	root := project(t, map[string]string{"checks.star": checks})
	rules, err := Rules(t.Context(), root, []Check{{ID: "acme/f", File: "checks.star", Function: "f"}}, Options{})
	if err != nil {
		return nil, err
	}
	return run(t, rules, filepath.Join(root, "pkg", "BUILD"), source)
}

func run(t *testing.T, rules []*linter.Rule, path, source string) ([]linter.Finding, error) {
	t.Helper()
	registry := linter.NewRegistry()
	if err := registry.Register(rules...); err != nil {
		t.Fatal(err)
	}
	return linter.NewDriver(registry).RunContent(path, []byte(source))
}

func messages(findings []linter.Finding) string {
	var out []string
	for _, f := range findings {
		out = append(out, fmt.Sprintf("%d:%d %s", f.Line, f.Column, f.Message))
	}
	return strings.Join(out, "\n")
}

func TestCheckReadsTheFile(t *testing.T) {
	const checks = `
def f(ctx, file):
    ctx.report(file, "%s %s" % (file.path, file.kind))
    for loaded in file.loads():
        for symbol in loaded.symbols:
            ctx.report(symbol, "%s %s as %s" % (loaded.module, symbol.name, symbol.local))
    for call in file.calls("*_test"):
        tags = call.arg("tags")
        if tags == None:
            ctx.report(call, "%s: no tags, lacks=%s" % (call.name, call.surely_lacks("tags")))
        elif tags.kind == "list":
            ctx.report(tags, " ".join([str(item.value) for item in tags.items]))
        else:
            ctx.report(tags, "unknown %s %s %s" % (tags.kind, tags.name, tags.value))
`
	const source = `load("//d:e.bzl", b = "a")
go_test(name = "a")
go_test(**kw)
go_test(tags = ["x", -1, 0x10, True, None, y])
go_test(tags = TAGS)
go_library(name = "z")
`
	got, err := lint(t, checks, source)
	if err != nil {
		t.Fatal(err)
	}
	const want = `1:1 pkg/BUILD BUILD
1:24 //d:e.bzl a as b
2:1 go_test: no tags, lacks=True
3:1 go_test: no tags, lacks=False
4:16 x None 16 True None None
5:16 unknown name TAGS None`
	if messages(got) != want {
		t.Errorf("findings:\n%s\nwant:\n%s", messages(got), want)
	}
	if got[0].Rule != "acme/f" || got[0].Severity != linter.SeverityWarning || got[0].Category != Category {
		t.Errorf("finding = %+v", got[0])
	}
}

// A check that cannot run fails the file, so that it never passes unnoticed.
func TestCheckFailures(t *testing.T) {
	for name, test := range map[string]struct{ checks, want string }{
		"raises":       {"def f(ctx, file):\n    fail(\"boom\")\n", "boom"},
		"endless":      {"def f(ctx, file):\n    for i in range(1000000000):\n        pass\n", "too many steps"},
		"message":      {"def f(ctx, file):\n    ctx.report(file, \"\")\n", "empty"},
		"target":       {"def f(ctx, file):\n    ctx.report(ctx, \"x\")\n", "cannot report"},
		"flood":        {"def f(ctx, file):\n    for i in range(2000):\n        ctx.report(file, \"x\")\n", "more than"},
		"pattern":      {"def f(ctx, file):\n    file.calls(\"[\")\n", "bad pattern"},
		"no function":  {"def g(ctx, file):\n    pass\n", "no function"},
		"parameters":   {"def f(file):\n    pass\n", "must take"},
		"syntax":       {"def f(:\n", "checks.star"},
		"endless init": {"X = [i for i in range(1000000000)]\ndef f(ctx, file):\n    pass\n", "checks.star"},
		"global state": {"S = []\ndef f(ctx, file):\n    S.append(1)\n", "frozen"},
		"missing load": {"load(\"no.star\", \"x\")\n", "no.star"},
		"outside":      {"load(\"../x.star\", \"x\")\n", "x.star"},
		"absolute":     {"load(\"/etc/passwd\", \"x\")\n", "relative"},
		"label":        {"load(\"//a:b.star\", \"x\")\n", "relative"},
		"loads itself": {"load(\"checks.star\", \"x\")\n", "itself"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := lint(t, test.checks, "a()\n")
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %v, want one naming %q", err, test.want)
			}
		})
	}
}

func TestModules(t *testing.T) {
	root := project(t, map[string]string{
		"tools/lint.star":      "load(\"lib/words.star\", \"WORD\")\ndef f(ctx, file):\n    ctx.report(file, WORD)\n",
		"tools/lib/words.star": "WORD = \"shared\"\n",
	})
	checks := []Check{{ID: "acme/f", File: "tools/lint.star", Function: "f", Severity: linter.SeverityError, HasSeverity: true}}
	rules, err := Rules(t.Context(), root, checks, Options{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := run(t, rules, filepath.Join(root, "a.bzl"), "")
	if err != nil || messages(got) != "1:1 shared" || got[0].Severity != linter.SeverityError {
		t.Errorf("findings %v, error %v", got, err)
	}

	outside := project(t, map[string]string{"secret.star": "X = 1\n"})
	if err := os.Symlink(filepath.Join(outside, "secret.star"), filepath.Join(root, "link.star")); err != nil {
		t.Skip("no symbolic links:", err)
	}
	checks[0].File = "link.star"
	if _, err := Rules(t.Context(), root, checks, Options{}); err == nil {
		t.Error("a link out of the project was read")
	}
}

func TestCanceled(t *testing.T) {
	root := project(t, map[string]string{"c.star": "def f(ctx, file):\n    pass\n"})
	ctx, cancel := context.WithCancel(t.Context())
	rules, err := Rules(ctx, root, []Check{{ID: "acme/f", File: "c.star", Function: "f"}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	registry := linter.NewRegistry()
	if err := registry.Register(rules...); err != nil {
		t.Fatal(err)
	}
	if _, err := linter.NewDriver(registry).RunContentContext(ctx, "a.bzl", nil); err == nil {
		t.Error("a canceled run succeeded")
	}
}
