package lsp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// lintConfigSource has a missing docstring, an unused loaded name that has a
// quick fix, and an unused parameter.
const lintConfigSource = "load(\":m.bzl\", \"gone\")\n\ndef f(a, b):\n    \"\"\"D.\"\"\"\n    return a\n"

// editorRules returns the sorted skylint codes of the diagnostics for path.
func editorRules(t *testing.T, s *Server, path string) []string {
	t.Helper()
	rules := []string{}
	for _, d := range s.computeDiagnostics(t.Context(), pathToURI(path), lintConfigSource) {
		if d.Source == "skylint" {
			rules = append(rules, d.Code.Value.(string))
		}
	}
	slices.Sort(rules)
	return rules
}

// commandRules returns what `skylint` prints for path, run in its directory.
func commandRules(t *testing.T, path string) []string {
	t.Helper()
	t.Chdir(filepath.Dir(path))
	var stdout, stderr bytes.Buffer
	skylint.RunWithIO(t.Context(), []string{"--format=json", filepath.Base(path)}, nil, &stdout, &stderr)
	var report struct {
		Files []struct {
			Findings []struct {
				Rule string `json:"rule"`
			} `json:"findings"`
		} `json:"files"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("%v: %s%s", err, stdout.String(), stderr.String())
	}
	rules := []string{}
	for _, file := range report.Files {
		for _, finding := range file.Findings {
			rules = append(rules, finding.Rule)
		}
	}
	slices.Sort(rules)
	return rules
}

func TestLintConfigMatchesCommand(t *testing.T) {
	const jsonConfig = `{"disable": ["module-docstring", "unused-variable"]}`
	for _, tc := range []struct {
		name  string
		files map[string]string
		env   string
		want  []string
	}{
		{"no config", nil, "", []string{"load", "module-docstring", "unused-variable"}},
		{"json", map[string]string{"proj/.skylint.json": jsonConfig}, "", []string{"load"}},
		{"toml", map[string]string{"proj/sky.toml": "[lint]\ndisable = [\"module-docstring\"]\n"}, "", []string{"load", "unused-variable"}},
		{"distant json over near toml", map[string]string{"proj/.skylint.json": jsonConfig, "proj/pkg/sky.toml": "[lint]\ndisable = [\"load\"]\n"}, "", []string{"load"}},
		{"project ban", map[string]string{"proj/sky.toml": "[lint]\ndisable = [\"all\"]\nenable = [\"acme/no-m\"]\n[[lint.ban]]\nid = \"acme/no-m\"\nload = \":m.bzl\"\nmessage = \"Use n.bzl.\"\n"}, "", []string{"acme/no-m"}},
		{"nearest toml", map[string]string{"proj/sky.toml": "[lint]\ndisable = [\"load\"]\n", "proj/pkg/sky.toml": ""}, "", []string{"load", "module-docstring", "unused-variable"}},
		{"above the opened folder", map[string]string{".skylint.json": jsonConfig}, "", []string{"load"}},
		{"environment", map[string]string{"env.toml": "[lint]\ndisable = [\"load\"]\n", "proj/sky.toml": ""}, "env.toml", []string{"module-docstring", "unused-variable"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			path := filepath.Join(base, "proj", "pkg", "a.bzl")
			createTestFile(t, base, "proj/pkg/a.bzl", lintConfigSource)
			for name, content := range tc.files {
				createTestFile(t, base, name, content)
			}
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}
			s := newBazelLintServer()
			s.rootURI = pathToURI(filepath.Join(base, "proj"))
			got := editorRules(t, s, path)
			if !slices.Equal(got, tc.want) {
				t.Errorf("editor reports %v, want %v", got, tc.want)
			}
			if command := commandRules(t, path); !slices.Equal(got, command) {
				t.Errorf("editor reports %v, skylint %v", got, command)
			}
		})
	}
}

// The editor finds a Starlark config where skylint does, but never runs it. It
// uses the default rules and says so once, instead of picking another file.
func TestLintConfigDoesNotRunStarlark(t *testing.T) {
	all := []string{"load", "module-docstring", "unused-variable"}
	const config = "def configure():\n    return {\"lint\": {\"disable\": [\"load\"]}}\n"
	for _, tc := range []struct{ name, file, env string }{
		{"config.sky", "proj/config.sky", ""},
		{"sky.star", "proj/sky.star", ""},
		{"environment", "env.star", "env.star"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}
			// Farther away, so skylint does not use it, and neither may the editor.
			createTestFile(t, base, "sky.toml", "[lint]\ndisable = [\"module-docstring\"]\n")
			createTestFile(t, base, "proj/a.bzl", lintConfigSource)
			createTestFile(t, base, tc.file, config)
			path := filepath.Join(base, "proj", "a.bzl")
			s, out := publishRecorder(t)
			for _, name := range []string{"proj/a.bzl", "proj/sub/b.bzl", "proj/a.bzl"} {
				if got := editorRules(t, s, filepath.Join(base, name)); !slices.Equal(got, all) {
					t.Errorf("%s reports %v, want the default rules", name, got)
				}
			}
			createTestFile(t, base, tc.file, config+"# edited\n")
			editorRules(t, s, path)
			got := messages(t, out)
			if len(got) != 1 || !strings.Contains(got[0], filepath.Join(base, tc.file)) || !strings.Contains(got[0], "does not run") {
				t.Errorf("messages = %q, want one that names the file", got)
			}
			// skylint still runs it.
			if got := commandRules(t, path); !slices.Equal(got, all[1:]) {
				t.Errorf("skylint reports %v, want %v", got, all[1:])
			}
			// Moving the rules to .skylint.json, as the message says, works.
			createTestFile(t, base, "proj/.skylint.json", `{"disable": ["load"]}`)
			if got := editorRules(t, s, path); !slices.Equal(got, all[1:]) {
				t.Errorf("with .skylint.json the editor reports %v, want %v", got, all[1:])
			}
		})
	}
}

func TestLintConfigCodeActionsAgree(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	path := filepath.Join(base, "a.bzl")
	s := newBazelLintServer()
	openDoc(s, pathToURI(path), lintConfigSource)
	whole := protocol.Range{End: protocol.Position{Line: 9}}
	if got := requestCodeActions(t, s, pathToURI(path), whole); len(got) != 1 {
		t.Fatalf("actions without a config = %v, want the load fix", got)
	}
	createTestFile(t, base, ".skylint.json", `{"disable": ["load"]}`)
	if got := requestCodeActions(t, s, pathToURI(path), whole); len(got) != 0 {
		t.Errorf("actions for a disabled rule = %v", got)
	}
}

// messages returns the texts of the window/showMessage notifications.
func messages(t *testing.T, out *syncBuffer) []string {
	t.Helper()
	var texts []string
	for _, m := range decodeResponses(t, out.String()) {
		if string(m["method"]) == `"window/showMessage"` {
			var params struct{ Message string }
			if err := json.Unmarshal(m["params"], &params); err != nil {
				t.Fatal(err)
			}
			texts = append(texts, params.Message)
		}
	}
	return texts
}

// An invalid config is reported once for each new problem, and the last valid
// rules stay in use.
func TestLintConfigInvalid(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	all := []string{"load", "module-docstring", "unused-variable"}
	base := t.TempDir()
	a, b := filepath.Join(base, "a.bzl"), filepath.Join(base, "sub", "b.bzl")
	s, out := publishRecorder(t)
	step := func(name, config string, want []string, told int) {
		t.Helper()
		createTestFile(t, base, ".skylint.json", config)
		for _, path := range []string{a, b, a} {
			if got := editorRules(t, s, path); !slices.Equal(got, want) {
				t.Errorf("%s: %s reports %v, want %v", name, filepath.Base(path), got, want)
			}
		}
		if got := messages(t, out); len(got) != told {
			t.Errorf("%s: messages = %q, want %d", name, got, told)
		} else if told > 0 && !strings.Contains(got[told-1], filepath.Join(base, ".skylint.json")) {
			t.Errorf("%s: message does not name the file: %q", name, got[told-1])
		}
	}
	step("broken from the start", `{"disable": [`, all, 1)
	step("fixed", `{"disable": ["load"]}`, all[1:], 1)
	step("unknown rule", `{"disable": ["no-such-rule"]}`, all[1:], 2)
	step("fixed again", `{"disable": ["module-docstring", "load"]}`, all[2:], 2)
	step("same mistake again", `{"disable": ["no-such-rule"]}`, all[2:], 3)

	// The message says which rules apply.
	for i, want := range []string{"uses the default lint rules", "keeps the last valid rules", "keeps the last valid rules"} {
		if got := messages(t, out)[i]; !strings.Contains(got, want) {
			t.Errorf("message %d = %q, want %q", i, got, want)
		}
	}

	// A file that was deleted is a new problem when it comes back.
	if err := os.Remove(filepath.Join(base, ".skylint.json")); err != nil {
		t.Fatal(err)
	}
	if got := editorRules(t, s, a); !slices.Equal(got, all) {
		t.Errorf("deleted: %v, want the default rules", got)
	}
	step("recreated", `{"disable": ["no-such-rule"]}`, all, 4)
	if err := os.Remove(filepath.Join(base, ".skylint.json")); err != nil {
		t.Fatal(err)
	}
	editorRules(t, s, a)
	step("recreated with the same message", `{"disable": ["no-such-rule"]}`, all, 5)
}

func TestLintConfigConflictToldOnce(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", "[lint]\ndisable = [\"load\"]\n")
	createTestFile(t, base, "config.sky", "def configure():\n    return {}\n")
	s, out := publishRecorder(t)
	for _, name := range []string{"a.bzl", "x/b.bzl", "a.bzl"} {
		if got := editorRules(t, s, filepath.Join(base, name)); len(got) != 3 {
			t.Errorf("%s reports %v, want the default rules", name, got)
		}
	}
	if got := messages(t, out); len(got) != 1 || !strings.Contains(got[0], "multiple config files") || !strings.Contains(got[0], "uses the default lint rules") {
		t.Errorf("messages = %q, want one", got)
	}

	// Solving it for one document ends it, so a new conflict is told.
	if err := os.Remove(filepath.Join(base, "config.sky")); err != nil {
		t.Fatal(err)
	}
	if got := editorRules(t, s, filepath.Join(base, "a.bzl")); len(got) != 2 {
		t.Errorf("solved: %v, want the rules of sky.toml", got)
	}
	createTestFile(t, base, "config.sky", "def configure():\n    return {}\n")
	editorRules(t, s, filepath.Join(base, "a.bzl"))
	if got := messages(t, out); len(got) != 2 {
		t.Errorf("messages = %q, want two", got)
	}
}

// Open documents are checked again when a config file changes.
func TestLintConfigEventRefreshesOpenDocuments(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	path := filepath.Join(base, "a.bzl")
	uri := pathToURI(path)
	for _, method := range []string{"workspace/didChangeWatchedFiles", "textDocument/didSave"} {
		s, out := publishRecorder(t)
		s.initialized = true
		openDoc(s, uri, lintConfigSource)
		if got := editorRules(t, s, path); !slices.Contains(got, "load") {
			t.Fatalf("rules before the config: %v", got)
		}
		createTestFile(t, base, "sky.toml", "[lint]\ndisable = [\"load\"]\n")
		config := pathToURI(filepath.Join(base, "sky.toml"))
		if _, err := lspCall(t, s, method, map[string]any{
			"changes":      []map[string]any{{"uri": config, "type": 1}},
			"textDocument": map[string]any{"uri": config},
		}); err != nil {
			t.Fatal(err)
		}
		if s.diagnosticJobs[uri] == nil {
			t.Fatalf("%s did not refresh the open document", method)
		}
		waitDiagnosticTest(t, diagnosticJobDone(s, uri))
		if text := out.String(); !strings.Contains(text, "module-docstring") || strings.Contains(text, `"code":"load"`) {
			t.Errorf("%s published %s", method, text)
		}
		if err := os.Remove(filepath.Join(base, "sky.toml")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLintConfigTooLarge(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, ".skylint.json", `{"disable": ["load"]}`)
	if err := os.Truncate(filepath.Join(base, ".skylint.json"), maxConfigBytes+1); err != nil {
		t.Fatal(err)
	}
	s, out := publishRecorder(t)
	if got := editorRules(t, s, filepath.Join(base, "a.bzl")); len(got) != 3 {
		t.Errorf("rules = %v, want the default ones", got)
	}
	if got := messages(t, out); len(got) != 1 || !strings.Contains(got[0], "too large") {
		t.Errorf("messages = %q", got)
	}
}

// Loading one config must not stop the linting of files that use another.
func TestLintConfigLoadBlocksOnlyItsFile(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "slow/.skylint.json", `{"disable": ["load"]}`)
	createTestFile(t, base, "fast/.skylint.json", `{"disable": ["load"]}`)
	d := newLintDrivers(nil, nil)
	started, release := make(chan struct{}), make(chan struct{})
	read := d.read
	d.read = func(source lintconfig.Source) (*linter.Config, error) {
		if strings.Contains(source.Path, "slow") {
			close(started) // panics if the file is loaded twice
			<-release
		}
		return read(source)
	}
	var slow sync.WaitGroup
	for range 2 {
		slow.Go(func() {
			if driver, _ := d.forDir(filepath.Join(base, "slow")); driver == d.defaults {
				t.Error("a file uses the default rules while its config is read")
			}
		})
	}
	<-started
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.forDir(filepath.Join(base, "fast"))
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Error("another config waits for the slow one")
	}
	close(release)
	slow.Wait()
	<-done
}

// A leading BOM and a non-BMP character put the start of the expression
// at different byte, rune and UTF-16 offsets.
func TestCartesianExpansionInEditorAndCommand(t *testing.T) {
	const src = "\ufeffpairs = (\"🚀\", [(x,y) for x in range(1001) for y in range(1000)])\n"
	const rule = "cartesian-expansion"
	for _, tc := range []struct{ name, config string }{
		{"sky.toml", "[lint]\ndisable = [\"all\"]\nenable = [\"cartesian-expansion\"]\n"},
		{".skylint.json", `{"disable":["all"],"enable":["cartesian-expansion"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("SKY_CONFIG", "")
			t.Chdir(dir)
			createTestFile(t, dir, tc.name, tc.config)
			createTestFile(t, dir, "demo.star", src)
			var stdout, stderr bytes.Buffer
			code := skylint.RunWithIO(t.Context(), []string{"--format=json", "demo.star"}, nil, &stdout, &stderr)
			var report struct {
				Files []struct {
					Findings []struct {
						Rule, Message, Severity string
						Line, Column            int
						EndColumn               int `json:"end_column"`
					}
				}
			}
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || code != 2 || len(report.Files) != 1 || len(report.Files[0].Findings) != 1 {
				t.Fatalf("exit %d, %v: %s%s", code, err, stdout.String(), stderr.String())
			}
			f := report.Files[0].Findings[0]
			if f.Rule != rule || f.Severity != "warning" || f.Line != 1 || f.Column != 16 || f.EndColumn != 65 || !strings.Contains(f.Message, "1001 × 1000 = 1001000") {
				t.Fatalf("unexpected finding: %+v", f)
			}
			s, _ := projectServer(t)
			uri := pathToURI(filepath.Join(dir, "demo.star"))
			var got []protocol.Diagnostic
			for _, d := range s.computeDiagnostics(t.Context(), uri, src) {
				if d.Source == "skylint" {
					got = append(got, d)
				}
			}
			if len(got) != 1 || got[0].Code.Value != rule || got[0].Message != f.Message || got[0].Range.Start.Character != 16 || got[0].Range.End.Character != 65 {
				t.Fatalf("editor diagnostics: %+v", got)
			}
		})
	}
}

// A JSON file would turn the bans off without a word, so the editor says so, as
// skylint does.
func TestLintConfigShadowedPolicies(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "proj/sky.toml", "[[lint.ban]]\nid = \"acme/no-m\"\nload = \":m.bzl\"\nmessage = \"m\"\n")
	createTestFile(t, base, "proj/.skylint.json", "{}")
	_, problem := newBazelLintServer().lintDrivers.forDir(filepath.Join(base, "proj"))
	if !strings.Contains(problem, "turns off") {
		t.Errorf("problem = %q", problem)
	}
}

// A typo must not turn the bans off either.
func TestLintConfigShadowedBrokenPolicies(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for text, want := range map[string]bool{
		"[[lint.ban]]\ncal = \"genrule\"\n":       true,
		"[[lint.ban]\n":                           true,
		"[lint]\nban = [{ cal = \"genrule\" }]\n": true,
		"zz = 1\n": false,
	} {
		base := t.TempDir()
		createTestFile(t, base, "proj/sky.toml", text)
		createTestFile(t, base, "proj/.skylint.json", "{}")
		_, problem := newBazelLintServer().lintDrivers.forDir(filepath.Join(base, "proj"))
		if got := strings.Contains(problem, "turns off"); got != want {
			t.Errorf("%q: problem = %q", text, problem)
		}
	}
}

// The editor never runs a check. It knows its name and says once that it does
// not run.
func TestLintConfigChecksDoNotRun(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", "[lint]\ndisable = [\"load\"]\n[lint.rules.\"acme/x\"]\nseverity = \"error\"\n[[lint.check]]\nid = \"acme/x\"\nfile = \"x.star\"\nfunction = \"f\"\n")
	createTestFile(t, base, "x.star", "def f(ctx, file):\n    ctx.report(file, \"ran\")\n")
	s, out := publishRecorder(t)
	for _, name := range []string{"a.bzl", "b/c.bzl", "a.bzl"} {
		if got := editorRules(t, s, filepath.Join(base, name)); len(got) != 2 {
			t.Errorf("%s reports %v", name, got)
		}
	}
	got := messages(t, out)
	if len(got) != 1 || !strings.Contains(got[0], "do not run here") || !strings.Contains(got[0], "Use a build of skylint with Starlark checks enabled.") {
		t.Errorf("messages = %q, want one", got)
	}
	// Reading the config again does not say it again.
	createTestFile(t, base, "sky.toml", "[lint]\ndisable = [\"load\"]\n[[lint.check]]\nid = \"acme/x\"\nfile = \"x.star\"\nfunction = \"f\"\n# edited\n")
	editorRules(t, s, filepath.Join(base, "a.bzl"))
	if got := messages(t, out); len(got) != 1 {
		t.Errorf("after an edit: messages = %q, want one", got)
	}
}

// A check that is off is no reason to tell the user anything.
func TestLintConfigChecksThatAreOff(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", "[lint]\ndisable = [\"check\"]\n[[lint.check]]\nid = \"acme/x\"\nfile = \"x.star\"\nfunction = \"f\"\n")
	s, out := publishRecorder(t)
	editorRules(t, s, filepath.Join(base, "a.bzl"))
	if got := messages(t, out); len(got) != 0 {
		t.Errorf("messages = %q, want none", got)
	}
}

func TestScopedPoliciesInEditor(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	const config = `[lint]
disable = ["all"]
enable = ["acme/ban", "acme/require", "acme/global", "acme/exclude"]
[[lint.ban]]
id = "acme/ban"
call = "genrule"
message = "Avoid genrule."
paths = ["services/**"]
exclude_paths = ["services/generated/**"]
[[lint.require]]
id = "acme/require"
call = "genrule"
args = ["tags"]
paths = ["services/**"]
exclude_paths = ["services/generated/**"]
[[lint.ban]]
id = "acme/global"
call = "genrule"
message = "Global ban."
[[lint.ban]]
id = "acme/exclude"
call = "genrule"
message = "Excluded ban."
exclude_paths = ["services/generated/**"]
`
	createTestFile(t, base, "sky.toml", config)
	for _, name := range []string{"services/app/BUILD", "services/generated/BUILD", "other/BUILD"} {
		createTestFile(t, base, name, "# saved file has no call\n")
	}
	s := newBazelLintServer()
	s.rootURI = pathToURI(base)
	check := func(name string, want []string) {
		t.Helper()
		var got []string
		// The buffer differs from the saved file, as it does while editing.
		for _, d := range s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, name)), "genrule(name = \"x\")\n") {
			if code, ok := d.Code.Value.(string); ok && d.Source == "skylint" && strings.HasPrefix(code, "acme/") {
				got = append(got, code)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: rules %v, want %v", name, got, want)
		}
	}
	check("services/app/BUILD", []string{"acme/ban", "acme/exclude", "acme/global", "acme/require"})
	check("services/generated/BUILD", []string{"acme/global"})
	check("other/BUILD", []string{"acme/exclude", "acme/global"})
	check("services/app/BUILD", []string{"acme/ban", "acme/exclude", "acme/global", "acme/require"})

	// A changed config must replace the scope for all documents using it.
	createTestFile(t, base, "sky.toml", strings.ReplaceAll(config, `paths = ["services/**"]`, `paths = ["other/**"]`))
	check("services/app/BUILD", []string{"acme/exclude", "acme/global"})
	check("other/BUILD", []string{"acme/ban", "acme/exclude", "acme/global", "acme/require"})

	// A nearer config defines paths relative to its own directory.
	createTestFile(t, base, "services/sky.toml", strings.ReplaceAll(config, `paths = ["services/**"]`, `paths = ["app/**"]`))
	check("services/app/BUILD", []string{"acme/ban", "acme/exclude", "acme/global", "acme/require"})
}
