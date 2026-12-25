package skyquery

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFixture writes a multi-file workspace in which several files load the
// same module, so any dependence on map iteration order changes the output.
func writeFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"lib/defs.bzl":      "def helper(name):\n    pass\n\nCONST = 1\n",
		"lib/base.bzl":      "load(\"//lib:defs.bzl\", \"helper\")\n\ndef base():\n    helper(\"b\")\n",
		"app/BUILD":         "load(\"//lib:defs.bzl\", \"helper\")\n\nhelper(name = \"app\")\ncc_library(name = \"lib\")\n",
		"x.bzl":             "load(\"//lib:defs.bzl\", \"helper\", \"CONST\")\n\ndef x():\n    helper(\"x\")\n",
		"tools/y.bzl":       "load(\"//lib:base.bzl\", \"base\")\nload(\"//lib:defs.bzl\", \"helper\")\n\ndef y():\n    base()\n",
		"tools/BUILD":       "load(\"//tools:y.bzl\", \"y\")\n\ny()\n",
		"pkg/a/a.bzl":       "load(\"//lib:defs.bzl\", \"helper\")\nA = 1\n",
		"pkg/b/b.bzl":       "load(\"//lib:defs.bzl\", \"helper\")\nB = 2\n",
		"pkg/c/c.bzl":       "load(\"//lib:defs.bzl\", \"helper\")\nC = 3\n",
		"pkg/d/d.bzl":       "load(\"//pkg/a:a.bzl\", \"A\")\nload(\"//lib:defs.bzl\", \"helper\")\n",
		"pkg/e/e.bzl":       "load(\"//pkg/b:b.bzl\", \"B\")\nload(\"//lib:base.bzl\", \"base\")\n",
		"internal/util.bzl": "def test_util():\n    pass\n\nload(\"//lib:defs.bzl\", \"helper\")\n",
		"internal/BUILD":    "load(\"//internal:util.bzl\", \"test_util\")\n\ntest_util()\n",
		"pkg/cyc/p.bzl":     "load(\"//pkg/cyc:q.bzl\", \"q\")\np = 1\n",
		"pkg/cyc/q.bzl":     "load(\"//pkg/cyc:p.bzl\", \"p\")\nq = 1\n",
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runQuery(t *testing.T, dir, format, q string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-workspace", dir, "-output", format, q}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("query %q (%s) exited %d: %s", q, format, code, stderr.String())
	}
	return stdout.String()
}

func TestRun_AllLoadsKeepsEveryLoadingFile(t *testing.T) {
	dir := writeFixture(t)
	out := runQuery(t, dir, "location", "allloads(//...)")
	for _, want := range []string{"app/BUILD:1: //lib:defs.bzl", "x.bzl:1: //lib:defs.bzl"} {
		if !strings.Contains(out, want) {
			t.Errorf("allloads(//...) missing %q\noutput:\n%s", want, out)
		}
	}
}

func TestRun_OutputIsDeterministic(t *testing.T) {
	dir := writeFixture(t)
	queries := []string{
		"files(//...)",
		"//...",
		"//pkg/...",
		"defs(//...)",
		"loads(//...)",
		"calls(helper, //...)",
		"calls(*, //...)",
		"assigns(//...)",
		"filter(\"^[a-z]\", defs(//...))",
		"loadedby(\"//lib:defs.bzl\")",
		"loadedby(\"//lib:base.bzl\")",
		"allloads(//...)",
		"allloads(//pkg/...)",
		"allloads(//...) + loads(//...)",
		"loads(//...) - loads(//pkg/...)",
		"loads(//...) ^ loads(//tools/...)",
	}
	const runs = 25
	for _, q := range queries {
		for _, format := range []string{"name", "location", "json", "count"} {
			t.Run(fmt.Sprintf("%s/%s", format, q), func(t *testing.T) {
				first := runQuery(t, dir, format, q)
				for i := 1; i < runs; i++ {
					if got := runQuery(t, dir, format, q); got != first {
						t.Fatalf("run %d differs from run 0\nfirst:\n%s\ngot:\n%s", i, first, got)
					}
				}
			})
		}
	}
}

func TestRun_HelpExamplesRunAndReturnResults(t *testing.T) {
	dir := writeFixture(t)
	var stdout, stderr bytes.Buffer
	RunWithIO(context.Background(), []string{"-help"}, nil, &stdout, &stderr)
	help := stderr.String() + stdout.String()
	for _, line := range strings.Split(help, "\n") {
		_, rest, ok := strings.Cut(line, "skyquery ")
		if !ok || !strings.Contains(rest, "'") {
			continue
		}
		start := strings.Index(rest, "'")
		end := strings.LastIndex(rest, "'")
		q := rest[start+1 : end]
		flags := strings.Fields(rest[:start])
		args := []string{"-workspace", dir}
		args = append(args, flags...)
		args = append(args, q)
		stdout.Reset()
		stderr.Reset()
		if code := RunWithIO(context.Background(), args, nil, &stdout, &stderr); code != 0 {
			t.Errorf("help example %q exited %d: %s", q, code, stderr.String())
			continue
		}
		if strings.TrimSpace(stdout.String()) == "" {
			t.Errorf("help example %q returned no results", q)
		}
	}
}

// load() is a statement, not a call: calls(load, ...) is empty by design and
// loads() is the documented way to list load statements.
func TestRun_LoadIsNotACall(t *testing.T) {
	dir := writeFixture(t)
	var stdout, stderr bytes.Buffer
	args := []string{"-workspace", dir, "calls(load, //...)"}
	if code := RunWithIO(context.Background(), args, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("calls(load, //...) exited %d, want 0: %s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "" {
		t.Errorf("calls(load, //...) stdout = %q, want empty", stdout.String())
	}
	if want := "load is a statement, not a call; use loads(...)"; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want hint %q", stderr.String(), want)
	}
	if out := runQuery(t, dir, "count", "loads(//...)"); strings.TrimSpace(out) == "0" {
		t.Error("loads(//...) found no load statements")
	}
}

// A load has the same fields whichever function found it. Only allloads adds the root,
// and names the module by its label.
func TestAllLoadsJSONHasModuleAndSymbols(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"a.star":     "load(\"//lib:b.star\", \"x\", z = \"y\")\n",
		"lib/b.star": "load(\"c.star\", \"x\", \"y\")\n",
		"lib/c.star": "x = 1\ny = 2\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := runQuery(t, root, "json", "allloads(//:a.star)")
	want := `{
  "query": "allloads(//:a.star)",
  "count": 2,
  "results": [
    {
      "root": "a.star",
      "type": "load",
      "name": "//lib:b.star",
      "file": "a.star",
      "line": 1,
      "module": "//lib:b.star",
      "symbols": {
        "x": "x",
        "z": "y"
      }
    },
    {
      "root": "a.star",
      "type": "load",
      "name": "//lib:c.star",
      "file": "lib/b.star",
      "line": 1,
      "module": "c.star",
      "symbols": {
        "x": "x",
        "y": "y"
      }
    }
  ]
}
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
