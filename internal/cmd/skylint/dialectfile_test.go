package skylint

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

// A dialect file makes skylint find the files of its host, also when a JSON file
// selects the rules and the flag gives a name that only sky.toml defines.
func TestDialectFile(t *testing.T) {
	const unused = "def f():\n    x = 1\n"
	files := map[string]string{
		"d.pyi": `dialect(name = "deploy", files = ["*.deploy"])`, "a.deploy": unused, "b.star": unused,
		"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
	}
	run := func(files map[string]string, args ...string) string {
		t.Helper()
		enterTree(t, files)
		code, stdout, stderr := lint(append(args, ".")...)
		if code == exitError {
			t.Fatalf("%v: %s", args, stderr)
		}
		return stdout
	}
	if out := run(files); !strings.Contains(out, "a.deploy") || !strings.Contains(out, "b.star") {
		t.Errorf("config: %s", out)
	}
	files[".skylint.json"] = "{}"
	if out := run(files, "--dialect=deploy"); !strings.Contains(out, "a.deploy") {
		t.Errorf("JSON rules and a name: %s", out)
	}
	delete(files, "sky.toml")
	if out := run(files, "--dialect=./d.pyi"); !strings.Contains(out, "a.deploy") {
		t.Errorf("path: %s", out)
	}
	if out := run(files); strings.Contains(out, "a.deploy") {
		t.Errorf("without the dialect file: %s", out)
	}
	files = map[string]string{"d.pyi": "dialect(name = \"d\")\nclass Env: ...", "a.star": "\"\"\"Nothing.\"\"\"\n"}
	enterTree(t, files)
	if code, _, stderr := lint("--dialect=./d.pyi", "a.star"); code != exitOK || !strings.Contains(stderr, "skylint: warning: ./d.pyi:2:7: class Env is a type that nothing uses") {
		t.Errorf("warning: code %d, stderr %q", code, stderr)
	}
}

// Where project files of two tools disagree, the dialect is a guess, and fixes for Bazel
// are held back. A definition that claims the file ends the doubt: there is nothing to
// hold back, and no fix for Bazel applies to a file of another tool.
func TestDefinitionEndsTheDoubt(t *testing.T) {
	const source = "\"\"\"D.\"\"\"\n\nload(\":t.bzl\", \"unused\")\n\nX = 1\n"
	for _, tc := range []struct {
		files, table string
		args         []string
		told         bool
		fixed        bool
	}{
		{files: "*.other", told: true},
		{files: "*.bzl"},
		{files: "*.other", args: []string{"--dialect=./d.pyi"}, told: true},
		{files: "*.bzl", args: []string{"--dialect=./d.pyi"}},
		{files: "*.bzl", args: []string{"--dialect=bazel"}, fixed: true},
		{files: "*.bzl", table: "[[dialect.rules]]\npaths = [\"a.bzl\"]\nuse = \"bazel\"\n", fixed: true},
	} {
		enterTree(t, map[string]string{
			"a.bzl": source, ".buckconfig": "", "MODULE.bazel": "",
			"d.pyi":    `dialect(name = "deploy", files = ["` + tc.files + `"])`,
			"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n" + tc.table,
		})
		if _, stdout, _ := lint(append(tc.args, ".")...); !strings.Contains(stdout, "(load)") {
			t.Errorf("%+v: no finding: %s", tc, stdout)
		}
		_, _, stderr := lint(append(tc.args, "--fix", ".")...)
		if told := strings.Contains(stderr, "not applied: found "); told != tc.told {
			t.Errorf("%+v: stderr %q", tc, stderr)
		}
		got, err := os.ReadFile("a.bzl")
		if err != nil {
			t.Fatal(err)
		}
		if fixed := string(got) != source; fixed != tc.fixed {
			t.Errorf("%+v: fixed %v:\n%s", tc, fixed, got)
		}
	}
}

// A dialect file can take the names of Buck2's build files, in a Buck2 project too.
func TestDialectFileClaimsBuck2Names(t *testing.T) {
	enterTree(t, map[string]string{
		"d.pyi": `dialect(name = "deploy", files = ["BUCK", "PACKAGE"])`, ".buckconfig": "", "BUCK": "", "PACKAGE": "",
		"sky.toml": "[dialect]\ndefinitions = [\"d.pyi\"]\n",
	})
	for _, args := range [][]string{{"."}, {"BUCK", "PACKAGE"}, {"--dialect=buck2", "."}} {
		_, stdout, stderr := lint(append([]string{"--format=json"}, args...)...)
		var report struct{ Dialects []classifier.FileDialect }
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatal(err, stderr)
		}
		if len(report.Dialects) != 2 || report.Dialects[0].Dialect != "deploy" || report.Dialects[1].Dialect != "deploy" {
			t.Errorf("%q: %+v", args, report.Dialects)
		}
	}
}

// skylint and skycheck give the same dialects and the same reasons.
func TestSameDialectsAsSkycheck(t *testing.T) {
	enterTree(t, map[string]string{
		"d.pyi":            `dialect(name = "deploy", files = ["Deployfile", "*.star"])`,
		"f.pyi":            `dialect(name = "flag", files = ["*.bzl"])`,
		"sky.toml":         "[dialect]\ndefinitions = [\"d.pyi\"]\n[[dialect.rules]]\npaths = [\"r\"]\nuse = \"starlark\"\n",
		"meta/.buckconfig": "", "meta/a.bzl": "", "meta/BUILD": "", "meta/Deployfile": "",
		"both/.buckconfig": "", "both/MODULE.bazel": "", "both/a.bzl": "", "both/a.star": "",
		"r/a.bzl": "", "r/a.star": "", "BUCK": "",
	})
	type report struct{ Dialects []classifier.FileDialect }
	for flag, by := range map[string]string{"": "definition marker name rule", "deploy": "flag marker name rule", "./f.pyi": "flag definition name rule marker", "buck2": "flag name definition"} {
		var args []string
		if flag != "" {
			args = []string{"--dialect=" + flag}
		}
		var fromLint, fromCheck report
		_, stdout, stderr := lint(append(args, "--format=json", ".")...)
		if err := json.Unmarshal([]byte(stdout), &fromLint); err != nil {
			t.Fatal(err, stderr)
		}
		var out, errOut bytes.Buffer
		skycheck.RunWithIO(context.Background(), append(args, "--json", "."), nil, &out, &errOut)
		if err := json.Unmarshal(out.Bytes(), &fromCheck); err != nil {
			t.Fatal(err, errOut.String())
		}
		if len(fromLint.Dialects) != 9 || !reflect.DeepEqual(fromLint, fromCheck) {
			t.Errorf("--dialect=%s:\nskylint  %+v\nskycheck %+v", flag, fromLint, fromCheck)
		}
		seen := map[string]bool{}
		for _, d := range fromLint.Dialects {
			seen[d.Reason.By] = true
			for _, file := range append(d.Reason.Conflict, d.Reason.File) {
				if filepath.IsAbs(file) || strings.Contains(file, `\`) {
					t.Errorf("--dialect=%s: the reason for %s names %s", flag, d.Path, file)
				}
			}
		}
		for _, want := range strings.Fields(by) {
			if !seen[want] {
				t.Errorf("--dialect=%s: nothing was decided by %s: %+v", flag, want, fromLint.Dialects)
			}
		}
	}
}
