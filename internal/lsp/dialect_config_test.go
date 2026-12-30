package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// dialectSource has a Bazel lint finding and, as Bazel's, one unknown name.
const dialectSource = "def f(name):\n    \"\"\"D.\"\"\"\n    native.java_library(name = name)\n\nx = attrs\n"

const buck2Table = "[dialect]\ndefault = \"buck2\"\n"

// dialectBuildSource changes when it is formatted as Bazel's.
const dialectBuildSource = "rule(\n    deps = [\"//a/b:b\"],\n    name = \"x\",\n)\n"

func editorFormat(t *testing.T, s *Server, uri, source string) string {
	t.Helper()
	openDoc(s, uri, source)
	edits, err := lspCall(t, s, "textDocument/formatting", map[string]any{"textDocument": map[string]any{"uri": uri}})
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range edits.([]protocol.TextEdit) {
		source = edit.NewText
	}
	return source
}

// The path of a document of another file system says nothing about local files.
func TestDialectConfigFormatsRemoteDocumentsByName(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", buck2Table)
	s, _ := projectServer(t)
	uri := "vscode-vfs://host" + strings.TrimPrefix(pathToURI(filepath.Join(base, "BUILD")), "file://")
	if got := editorFormat(t, s, uri, dialectBuildSource); got == dialectBuildSource {
		t.Error("a remote document follows a local sky.toml")
	}
}

// projectServer is the server that skyls runs.
func projectServer(t *testing.T) (*Server, *syncBuffer) {
	t.Helper()
	s, err := NewProjectServer(nil, dialects.NewProvider(), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	s.initialized = true
	s.diagnosticDelay = 0
	var out syncBuffer
	conn := NewConn(&mockConn{Reader: strings.NewReader(""), Writer: &out}, s)
	out.conn = conn
	s.SetConn(conn)
	return s, &out
}

// editorDialect says what the diagnostics of dialectSource treat path as.
func editorDialect(t *testing.T, s *Server, path string) string {
	t.Helper()
	lint, check := false, false
	for _, d := range s.computeDiagnostics(t.Context(), pathToURI(path), dialectSource) {
		lint = lint || d.Code.Value == "native-java-library"
		check = check || strings.Contains(d.Message, "undefined: attrs")
	}
	return dialectOf(t, path, lint, check)
}

func dialectOf(t *testing.T, path string, lint, check bool) string {
	t.Helper()
	if lint != check {
		t.Errorf("%s: skylint sees Bazel: %v, skycheck: %v", path, lint, check)
	}
	if lint {
		return "bazel"
	}
	return "buck2"
}

// A global that is set twice gets one message: an error where the host rejects the
// file, skylint's warning where it is allowed, and nothing in the files of Buck2.
func TestRedefinedVariableInTheEditor(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for file, want := range map[string][]string{
		"BUCK":     nil,
		"q.bxl":    nil,
		"BUILD":    {"redefined-variable"},
		"defs.bzl": {"resolve-error"},
		"a.star":   {"resolve-error"},
	} {
		s, _ := projectServer(t)
		uri := pathToURI(filepath.Join(t.TempDir(), file))
		var got []string
		for _, d := range s.computeDiagnostics(t.Context(), uri, "VERSION = \"1\"\nVERSION = \"2\"\n") {
			if d.Range.Start.Line == 1 {
				got = append(got, fmt.Sprint(d.Code.Value))
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", file, got, want)
		}
	}
}

// sameReason compares why the editor and a command take a file for a dialect.
func sameReason(t *testing.T, tool string, want classifier.Classification, report []byte) {
	t.Helper()
	var got struct{ Dialects []classifier.FileDialect }
	if err := json.Unmarshal(report, &got); err != nil || len(got.Dialects) != 1 {
		t.Fatalf("%s: %v: %s", tool, err, report)
	}
	d := got.Dialects[0]
	// The command names files relative to its working directory, which has no
	// symlinks on some systems.
	resolved := func(r classifier.Reason) classifier.Reason {
		if r.File == "" {
			return r
		}
		path, err := filepath.Abs(r.File)
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		if err != nil {
			t.Fatal(err)
		}
		r.File = path
		return r
	}
	if d.Dialect != want.Dialect || !reflect.DeepEqual(resolved(d.Reason), resolved(want.Reason)) {
		t.Errorf("%s: %s because of %+v, the editor: %s because of %+v", tool, d.Dialect, d.Reason, want.Dialect, want.Reason)
	}
}

// The editor and the commands take a file for the same dialect.
func TestDialectConfigMatchesCommands(t *testing.T) {
	const rules = "[[dialect.rules]]\npaths = [\"pkg/lib\"]\nuse = \"buck2\"\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		env   string
		want  string // of pkg/a.bzl and of pkg/lib/a.bzl
	}{
		{"no file", nil, "", "bazel bazel"},
		{"default", map[string]string{"sky.toml": buck2Table}, "", "buck2 buck2"},
		{"rule relative to the file", map[string]string{"sky.toml": rules}, "", "bazel buck2"},
		{"rule over default", map[string]string{"sky.toml": "[dialect]\ndefault = \"buck2\"\n[[dialect.rules]]\npaths = [\"**/lib/**\"]\nuse = \"bazel\"\n"}, "", "buck2 bazel"},
		{"JSON selects the rules", map[string]string{"sky.toml": rules, "pkg/.skylint.json": "{}"}, "", "bazel buck2"},
		{"nearest file", map[string]string{"sky.toml": buck2Table, "pkg/sky.toml": ""}, "", "bazel bazel"},
		{"marker", map[string]string{".buckconfig": ""}, "", "buck2 buck2"},
		{"nearest marker", map[string]string{".buckconfig": "", "pkg/lib/WORKSPACE": ""}, "", "buck2 bazel"},
		{"two markers", map[string]string{".buckconfig": "", "MODULE.bazel": ""}, "", "bazel bazel"},
		{"table over marker", map[string]string{"sky.toml": rules, "MODULE.bazel": "", "pkg/lib/REPO.bazel": ""}, "", "bazel buck2"},
		{"environment", map[string]string{"env/x.toml": buck2Table, "sky.toml": ""}, "env/x.toml", "buck2 buck2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}
			for name, content := range tc.files {
				createTestFile(t, base, name, content)
			}
			s, out := projectServer(t)
			var editor, command []string
			for _, name := range []string{"pkg/a.bzl", "pkg/lib/a.bzl"} {
				createTestFile(t, base, name, dialectSource)
				path := filepath.Join(base, name)
				editor = append(editor, editorDialect(t, s, path))
				lint := slices.Contains(commandRules(t, path), "native-java-library")
				class, err := s.dialects.Classify(path)
				if err != nil {
					t.Fatal(err)
				}
				var stdout, stderr bytes.Buffer
				skylint.RunWithIO(t.Context(), []string{"--format=json", path}, nil, &stdout, &stderr)
				sameReason(t, "skylint", class, stdout.Bytes())
				stdout.Reset()
				skycheck.RunWithIO(t.Context(), []string{"--json", path}, nil, &stdout, &stderr)
				sameReason(t, "skycheck", class, stdout.Bytes())
				stdout.Reset()
				skycheck.RunWithIO(t.Context(), []string{"a.bzl"}, nil, &stdout, &stderr)
				command = append(command, dialectOf(t, path, lint, strings.Contains(stdout.String(), "undefined: attrs")))

				// Formatting shows the dialect only in build files.
				build := filepath.Join(filepath.Dir(path), "BUILD")
				createTestFile(t, filepath.Dir(build), "BUILD", dialectBuildSource)
				stdout.Reset()
				skyfmt.RunWithIO(t.Context(), []string{"BUILD"}, nil, &stdout, &stderr)
				formatted := editorFormat(t, s, pathToURI(build), dialectBuildSource)
				if formatted != stdout.String() {
					t.Errorf("%s: the editor formats\n%s, skyfmt\n%s", build, formatted, stdout.String())
				}
				if buck2 := formatted == dialectBuildSource; buck2 != (editor[len(editor)-1] == "buck2") {
					t.Errorf("%s: formatted like Buck2: %v, but %s is %s", build, buck2, name, editor[len(editor)-1])
				}
			}
			if got := strings.Join(editor, " "); got != tc.want {
				t.Errorf("editor: %s, want %s", got, tc.want)
			}
			if got := strings.Join(command, " "); got != tc.want {
				t.Errorf("commands: %s, want %s", got, tc.want)
			}
			if got := messages(t, out); len(got) != 0 {
				t.Errorf("messages = %q", got)
			}
		})
	}
}

// Every feature asks the same classifier, also before the first diagnostics.
func TestDialectConfigReachesEveryFeature(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", buck2Table)
	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)
	for name, want := range map[string]string{"new/a.bzl": "buck2", "MODULE.bazel": "bazel", "BUILD": "buck2"} {
		path := filepath.Join(base, name) // the file and new/ do not exist
		if got, _ := s.getDialectAndKind(pathToURI(path)); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
		if got := classify(s.ensureWorkspace().classifier, path).Dialect; got != want {
			t.Errorf("%s in the index: %s, want %s", name, got, want)
		}
	}
	for _, uri := range []string{"untitled:a.bzl", "a.bzl"} {
		if got, _ := s.getDialectAndKind(uri); got != "bazel" {
			t.Errorf("%s: %s, want the file name to decide", uri, got)
		}
	}
}

func TestBazelAPIFollowsProjectDialect(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "MODULE.bazel", "")
	createTestFile(t, base, "cell/.buckconfig", "")
	createTestFile(t, base, "cell/nested/REPO.bazel", "")
	createTestFile(t, base, "mixed/.buckconfig", "")
	createTestFile(t, base, "mixed/MODULE.bazel", "")
	createTestFile(t, base, "mixed/sky.toml", buck2Table)
	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)
	for _, tc := range []struct {
		path  string
		bazel bool
	}{
		{"defs.bzl", true},
		{"cell/defs.bzl", false},
		{"cell/nested/defs.bzl", true},
		{"mixed/defs.bzl", false},
	} {
		uri := pathToURI(filepath.Join(base, tc.path))
		got := labels(complete(t, s, uri, "attr."))
		if slices.Contains(got, "label_list_dict") != tc.bazel {
			t.Errorf("%s: attr completion = %v", tc.path, got)
		}
		if hover := hoverAt(t, s, uri, "rule()", 0, 1); strings.Contains(hover, "implementation") != tc.bazel {
			t.Errorf("%s: rule hover = %q", tc.path, hover)
		}
	}
}

// A quick fix does not add a Bazel load to a file of Buck2.
func TestDialectConfigQuickFix(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	const (
		bazelTable = "[dialect]\ndefault = \"bazel\"\n"
		starlark   = "def configure():\n    return {%q: {}}\n"
	)
	for _, tc := range []struct {
		name, content string
		markers       []string
		want          int
	}{
		{"sky.toml", "", nil, 1},
		{"sky.toml", buck2Table, nil, 0},
		{"sky.toml", "", []string{".buckconfig"}, 0},
		{"sky.toml", "", []string{"MODULE.bazel"}, 1},
		// Two markers leave it open, until the table says it.
		{"sky.toml", "", []string{".buckconfig", "MODULE.bazel"}, 0},
		{"sky.toml", bazelTable, []string{".buckconfig", "MODULE.bazel"}, 1},
		// A table that cannot be used might say Buck2.
		{"sky.toml", "[dialect", []string{"MODULE.bazel"}, 0},
		{"sky.toml", bazelTable + strings.Repeat("#", maxConfigBytes), nil, 0},
		{"config.sky", fmt.Sprintf(starlark, "dialect"), nil, 0},
		{"config.sky", fmt.Sprintf(starlark, "lint"), nil, 1},
		{"config.sky", strings.Repeat("#", maxConfigBytes+1), nil, 0},
	} {
		config, want := tc.name+" "+tc.content[:min(len(tc.content), 60)]+strings.Join(tc.markers, " "), tc.want
		base := t.TempDir()
		createTestFile(t, base, tc.name, tc.content)
		for _, name := range tc.markers {
			createTestFile(t, base, name, "")
		}
		s, _ := projectServer(t)
		s.rootURI = pathToURI(base) // there are no fixes outside the opened folder
		uri := pathToURI(filepath.Join(base, "BUILD"))
		openDoc(s, uri, buildtoolsLintSource)
		if got := requestCodeActions(t, s, uri, protocol.Range{End: protocol.Position{Line: 1}}); len(got) != want {
			t.Errorf("config %q: %d actions, want %d: %+v", config, len(got), want, got)
		}
		found := false
		for _, d := range s.computeDiagnostics(t.Context(), uri, buildtoolsLintSource) {
			found = found || strings.HasPrefix(fmt.Sprint(d.Code.Value), "native-")
		}
		if buck2 := tc.content == buck2Table || len(tc.markers) == 1 && tc.markers[0] == ".buckconfig"; found == buck2 {
			t.Errorf("config %q: finding shown: %v", config, found)
		}
	}
}

// With lint rules from JSON, skylint does not run a Starlark config and goes on without
// the file that SKY_CONFIG names. Then it applies a fix that adds a load exactly when the editor offers it.
func TestDialectConfigFixesMatchSkylint(t *testing.T) {
	const table = "def configure():\n    return {\"dialect\": {\"default\": \"buck2\"}}\n"
	const bazelTable = "[dialect]\ndefault = \"bazel\"\n"
	for _, tc := range []struct {
		name  string
		env   string // the value of SKY_CONFIG
		files map[string]string
		fixed bool
		told  string // in the note about fixes
	}{
		{"SKY_CONFIG names no file", "gone.toml", nil, false, "SKY_CONFIG names"},
		{"SKY_CONFIG names no Starlark file", "gone.sky", nil, false, "SKY_CONFIG names"},
		{"SKY_CONFIG names a directory", "dir.toml", map[string]string{"dir.toml/x": ""}, false, "SKY_CONFIG names"},
		{"SKY_CONFIG names another format", "x.yaml", map[string]string{"x.yaml": ""}, false, "SKY_CONFIG names"},
		{"SKY_CONFIG names a table", "x.toml", map[string]string{"x.toml": bazelTable}, true, ""},
		{"no table", "", map[string]string{"config.sky": "def configure():\n    return {}\n"}, true, ""},
		{"table", "", map[string]string{"config.sky": table}, false, "config.sky"},
		{"table in sky.star", "", map[string]string{"sky.star": table}, false, "sky.star"},
		{"table and a marker", "", map[string]string{"config.sky": table, "MODULE.bazel": ""}, false, "config.sky"},
		{"table and two markers", "", map[string]string{"config.sky": table, "MODULE.bazel": "", ".buckconfig": ""}, false, "config.sky"},
		{"sky.toml beside it", "", map[string]string{"config.sky": table, "sky.toml": bazelTable}, true, ""},
		{"empty sky.toml beside it", "", map[string]string{"config.sky": table, "sky.toml": ""}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Chdir(base)
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}
			for name, content := range tc.files {
				createTestFile(t, base, name, content)
			}
			createTestFile(t, base, ".skylint.json", "{}")
			createTestFile(t, base, "BUILD", buildtoolsLintSource)
			s, _ := projectServer(t)
			s.rootURI = pathToURI(base)
			uri := pathToURI(filepath.Join(base, "BUILD"))
			openDoc(s, uri, buildtoolsLintSource)
			offered := len(requestCodeActions(t, s, uri, protocol.Range{End: protocol.Position{Line: 1}})) > 0

			lint := func(args ...string) (stdout, stderr string) {
				var out, errs bytes.Buffer
				if code := skylint.RunWithIO(t.Context(), append(args, "BUILD"), nil, &out, &errs); code == 1 {
					t.Errorf("skylint %q failed: %s", args, errs.String())
				}
				return out.String(), errs.String()
			}
			// The other fix that needs a certain dialect removes a load.
			const unused = "load(\":t.bzl\", \"unused\")\n\nX = 1\n"
			createTestFile(t, base, "a.bzl", unused)
			loadURI := pathToURI(filepath.Join(base, "a.bzl"))
			openDoc(s, loadURI, unused)
			removal := len(requestCodeActions(t, s, loadURI, protocol.Range{End: protocol.Position{Line: 1}})) > 0
			var loadDiff, errs bytes.Buffer
			skylint.RunWithIO(t.Context(), []string{"--fix", "--diff", "a.bzl"}, nil, &loadDiff, &errs)
			if removed := strings.Contains(loadDiff.String(), "-load("); removed != tc.fixed || removal != tc.fixed {
				t.Errorf("skylint removes the load: %v, the editor offers it: %v, want %v\n%s", removed, removal, tc.fixed, errs.String())
			}

			diff, stderr := lint("--fix", "--diff")
			if fixed := strings.Contains(diff, "+load("); fixed != tc.fixed || offered != tc.fixed {
				t.Errorf("skylint fixes: %v, the editor offers: %v, want %v\n%s", fixed, offered, tc.fixed, stderr)
			}
			const note = "fix(es) for Bazel not applied: "
			if got := strings.Count(stderr, note); got == 1 != (tc.told != "") || !strings.Contains(stderr, tc.told+" may say") && tc.told != "" {
				t.Errorf("note about %q: %s", tc.told, stderr)
			}
			if report, _ := lint(); !strings.Contains(report, "native-") {
				t.Errorf("the finding is gone: %s", report)
			}
			if diff, stderr := lint("--fix", "--diff", "--dialect=bazel"); !strings.Contains(diff, "+load(") || strings.Contains(stderr, note) {
				t.Errorf("--dialect=bazel: %s%s", diff, stderr)
			}
		})
	}
}

// A .bzl file of Bazel or Buck2 may have type annotations, and a plain one may not.
func TestDialectConfigAnnotatedFiles(t *testing.T) {
	const (
		source     = "\"\"\"D.\"\"\"\n\nload(\":t.bzl\", \"T\")\n\ndef f(x: list[T]) -> str | None:\n    \"\"\"D.\"\"\"\n    return x\n"
		notAllowed = "type annotations are not allowed"
	)
	for _, tc := range []struct {
		name, content string
		accepted      bool
	}{
		{"sky.toml", buck2Table, true},
		{"sky.toml", "[[dialect.rules]]\npaths = [\"*.bzl\"]\nuse = \"buck2\"\n", true},
		{".buckconfig", "", true},
		{"MODULE.bazel", "", true},
		{"sky.toml", "", true},
		{"sky.toml", "[dialect]\ndefault = \"starlark\"\n", false},
	} {
		t.Run(tc.name+" "+tc.content, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			base := t.TempDir()
			t.Chdir(base)
			createTestFile(t, base, tc.name, tc.content)
			createTestFile(t, base, "BUILD.bazel", "")
			createTestFile(t, base, "t.bzl", "T = 1\n")
			createTestFile(t, base, "a.bzl", source)
			s, _ := projectServer(t)
			var editor []string
			for _, d := range s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "a.bzl")), source) {
				editor = append(editor, d.Message)
			}
			run := func(tool func(context.Context, []string, io.Reader, io.Writer, io.Writer) int) (int, string) {
				var out bytes.Buffer
				code := tool(t.Context(), []string{"a.bzl"}, nil, &out, &out)
				return code, out.String()
			}
			lintCode, lint := run(skylint.RunWithIO)
			checkCode, check := run(skycheck.RunWithIO)
			if lintCode != 0 {
				t.Errorf("skylint: code %d, %s", lintCode, lint)
			}
			if tc.accepted {
				if len(editor) != 0 || checkCode != 0 {
					t.Errorf("editor: %q, skycheck: code %d, %s", editor, checkCode, check)
				}
			} else if !strings.Contains(strings.Join(editor, "\n"), notAllowed) || !strings.Contains(check, notAllowed) {
				t.Errorf("accepted: editor %q, skycheck %s", editor, check)
			}
		})
	}
}

// An edit of the table counts at the next check of a document. A report of the
// change, or a save in the editor, counts for everything at once.
func TestDialectConfigReload(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	path := filepath.Join(base, "sub", "a.bzl")
	s, _ := projectServer(t)
	dialect := func() string { d, _ := s.getDialectAndKind(pathToURI(path)); return d }
	if got := dialect(); got != "bazel" {
		t.Fatalf("without a file: %s", got)
	}
	createTestFile(t, base, "sky.toml", buck2Table)
	if got := editorDialect(t, s, path); got != "buck2" || dialect() != got {
		t.Errorf("new file: diagnostics %s, others %s", got, dialect())
	}
	createTestFile(t, base, "sky.toml", "[dialect]\ndefault = \"starlark\"\n")
	s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "other.bzl")), "")
	if got := dialect(); got != "starlark" {
		t.Errorf("a check in another folder read the new content, but this one has %s", got)
	}
	for _, method := range []string{"workspace/didChangeWatchedFiles", "textDocument/didSave"} {
		// The file in sub/ is new, so what was stored for sub/ is wrong.
		createTestFile(t, base, "sub/sky.toml", buck2Table)
		config := pathToURI(filepath.Join(base, "sub", "sky.toml"))
		notify := func() {
			t.Helper()
			if _, err := lspCall(t, s, method, map[string]any{
				"changes":      []map[string]any{{"uri": config, "type": 1}},
				"textDocument": map[string]any{"uri": config},
			}); err != nil {
				t.Fatal(err)
			}
		}
		notify()
		if got := dialect(); got != "buck2" {
			t.Errorf("%s: %s, want buck2", method, got)
		}
		if err := os.Remove(filepath.Join(base, "sub", "sky.toml")); err != nil {
			t.Fatal(err)
		}
		notify()
		if got := dialect(); got != "starlark" {
			t.Errorf("%s after the removal: %s, want starlark", method, got)
		}
	}
}

// The editor never runs a Starlark config. It says so once if dialects are lost.
func TestDialectConfigDoesNotRunStarlark(t *testing.T) {
	const (
		table   = "def configure():\n    return {\"dialect\": {\"default\": \"buck2\"}}\n"
		endless = "def configure():\n    for _ in range(1000000000):\n        pass\n"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		told  bool
		want  string
	}{
		{"table", map[string]string{"config.sky": table}, true, "bazel"},
		{"table in sky.star", map[string]string{"sky.star": table}, true, "bazel"},
		{"no table", map[string]string{"config.sky": endless}, false, "bazel"},
		{"sky.toml beside it", map[string]string{"config.sky": table, "sky.toml": buck2Table}, false, "buck2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			base := t.TempDir()
			for name, content := range tc.files {
				createTestFile(t, base, name, content)
			}
			createTestFile(t, base, ".skylint.json", "{}") // no message about lint rules
			s, out := projectServer(t)
			for _, name := range []string{"a.bzl", "x/b.bzl", "a.bzl"} {
				if got := editorDialect(t, s, filepath.Join(base, name)); got != tc.want {
					t.Errorf("%s: %s, want %s", name, got, tc.want)
				}
			}
			got := messages(t, out)
			if tc.told != (len(got) == 1 && strings.Contains(got[0], "does not use the dialects of "+base)) || !tc.told && len(got) != 0 {
				t.Errorf("messages = %q", got)
			}
		})
	}
}

// While a table that was valid is broken, the editor keeps its dialects but offers no
// fix that depends on them.
func TestDialectConfigQuickFixWhileBroken(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)
	uri := pathToURI(filepath.Join(base, "BUILD"))
	openDoc(s, uri, buildtoolsLintSource)
	for _, step := range []struct {
		config string
		want   int
	}{{"[dialect]\ndefault = \"bazel\"\n", 1}, {"[dialect", 0}, {"[dialect]\ndefault = \"bazel\" \n", 1}} {
		createTestFile(t, base, "sky.toml", step.config)
		s.computeDiagnostics(t.Context(), uri, buildtoolsLintSource)
		if got := requestCodeActions(t, s, uri, protocol.Range{End: protocol.Position{Line: 1}}); len(got) != step.want {
			t.Errorf("%q: %d actions, want %d", step.config, len(got), step.want)
		}
	}
}

// A marker counts at the next check of a document, and at once when it is reported.
func TestDialectMarkerReload(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	path := filepath.Join(base, "sub", "a.bzl")
	s, _ := projectServer(t)
	dialect := func() string { d, _ := s.getDialectAndKind(pathToURI(path)); return d }
	if got := dialect(); got != "bazel" {
		t.Fatalf("without a marker: %s", got)
	}
	createTestFile(t, base, ".buckconfig", "")
	if got := dialect(); got != "bazel" {
		t.Errorf("a request looked at the disk again: %s", got)
	}
	if got := editorDialect(t, s, path); got != "buck2" || dialect() != got {
		t.Errorf("new marker: diagnostics %s, others %s", got, dialect())
	}
	if err := os.Remove(filepath.Join(base, ".buckconfig")); err != nil {
		t.Fatal(err)
	}
	if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{
		"changes": []map[string]any{{"uri": pathToURI(filepath.Join(base, ".buckconfig")), "type": 3}},
	}); err != nil {
		t.Fatal(err)
	}
	if got := dialect(); got != "bazel" {
		t.Errorf("after the report: %s", got)
	}
}

// The path of a document that is not a local file says nothing about local markers.
func TestDialectMarkersOnlyForLocalDocuments(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, ".buckconfig", "")
	t.Chdir(base)
	s, _ := projectServer(t)
	remote := "vscode-vfs://host" + strings.TrimPrefix(pathToURI(filepath.Join(base, "BUILD")), "file://")
	for _, uri := range []string{"untitled:a.bzl", "a.bzl", remote} {
		if got, _ := s.getDialectAndKind(uri); got != "bazel" {
			t.Errorf("%s: %s", uri, got)
		}
	}
	if got := editorFormat(t, s, remote, dialectBuildSource); got == dialectBuildSource {
		t.Error("a remote document follows a local marker")
	}
}

// A table that is not valid is told once, and the last valid one stays.
func TestDialectConfigInvalid(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, ".skylint.json", "{}")
	s, out := projectServer(t)
	told := 0
	for _, step := range []struct{ config, want, message string }{
		{"[dialect]\ndefault = \"buck3\"\n", "bazel", "goes by the file names. config"},
		{buck2Table, "buck2", ""},
		{"[dialect", "buck2", "keeps the last valid ones"},
		{"[[dialect.rules]]\npaths = [\"BUCK\"]\nuse = \"bazel\"\n", "buck2", "would do nothing"},
		{strings.Repeat("#", maxConfigBytes+1), "buck2", "too large"},
		{"", "bazel", ""},
	} {
		createTestFile(t, base, "sky.toml", step.config)
		for _, name := range []string{"a.bzl", "x/b.bzl", "a.bzl"} {
			// Another request may read the file first. It must not swallow the message.
			if got, _ := s.getDialectAndKind(pathToURI(filepath.Join(base, name))); name == "x/b.bzl" && got != step.want {
				t.Errorf("%.40q: request sees %s, want %s", step.config, got, step.want)
			}
			if got := editorDialect(t, s, filepath.Join(base, name)); got != step.want {
				t.Errorf("%.40q: %s is %s, want %s", step.config, name, got, step.want)
			}
		}
		if step.message != "" {
			told++
		}
		got := messages(t, out)
		if len(got) != told || step.message != "" && (!strings.Contains(got[told-1], step.message) || !strings.Contains(got[told-1], filepath.Join(base, "sky.toml"))) {
			t.Fatalf("%.40q: messages = %q, want %d, the last with %q", step.config, got, told, step.message)
		}
	}
}

// The editor formats nothing where skyfmt refuses to: with a table that was never
// valid. After a valid one, that one stays in use.
func TestDialectConfigInvalidFormatting(t *testing.T) {
	const invalid = "[dialect]\ndefault = \"no\"\n"
	const starlark = "def configure():\n    return {\"dialect\": {}}\n"
	bazelForm := func(text string) bool { return strings.Contains(text, `["//a/b"]`) }
	for _, tc := range []struct {
		name          string
		env           string
		file, content string
		formats       bool
		messages      int
	}{
		{"never valid", "", "sky.toml", invalid, false, 1},
		{"too large", "", "sky.toml", strings.Repeat("#", maxConfigBytes+1), false, 1},
		{"missing file", "gone.toml", "sky.toml", "", false, 1},
		{"missing Starlark file", "gone.sky", "sky.toml", "", false, 1},
		{"a directory", "dir.toml", "dir.toml/x", "", false, 1},
		{"another format", "x.yaml", "x.yaml", "", false, 1},
		{"no table", "", "sky.toml", "", true, 0},
		{"Starlark that is not run", "", "config.sky", starlark, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}
			createTestFile(t, base, tc.file, tc.content)
			createTestFile(t, base, "BUILD.bazel", dialectBuildSource)
			t.Chdir(base)
			s, out := projectServer(t)
			for _, name := range []string{"BUILD", "BUILD.bazel"} {
				uri := pathToURI(filepath.Join(base, name))
				s.computeDiagnostics(t.Context(), uri, dialectBuildSource)
				if got := editorFormat(t, s, uri, dialectBuildSource); bazelForm(got) != tc.formats || !tc.formats && got != dialectBuildSource {
					t.Errorf("%s: formatted = %s", name, got)
				}
			}
			if got := messages(t, out); len(got) != tc.messages {
				t.Errorf("messages = %q, want %d", got, tc.messages)
			}
			// The editor refuses files that are larger than those of a command.
			var stdout, stderr bytes.Buffer
			code := skyfmt.RunWithIO(t.Context(), []string{"BUILD.bazel"}, nil, &stdout, &stderr)
			if tc.name != "too large" && ((code == 0) != tc.formats || bazelForm(stdout.String()) != tc.formats) {
				t.Errorf("skyfmt: code %d, %s%s", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestDialectConfigFormattingKeepsTheLastTable(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	s, _ := projectServer(t)
	uri := pathToURI(filepath.Join(base, "BUILD"))
	for _, step := range []struct {
		config string
		bazel  bool
	}{{"[dialect]\ndefault = \"bazel\"\n", true}, {"[dialect", true}, {buck2Table, false}} {
		createTestFile(t, base, "sky.toml", step.config)
		if got := editorFormat(t, s, uri, dialectBuildSource); (got != dialectBuildSource) != step.bazel {
			t.Errorf("%q: formatted = %s", step.config, got)
		}
	}
}

// The diagnostic about tabs says what formatting does, also if the dialect
// decides it.
func TestDialectConfigTabIndentation(t *testing.T) {
	const source = "def f():\n\tpass  \n"
	for _, tc := range []struct {
		config, message string
		formatted       bool
	}{
		{"", "cleans only", true},
		{buck2Table, "changes nothing", false},
	} {
		t.Setenv("SKY_CONFIG", "")
		base := t.TempDir()
		createTestFile(t, base, "sky.toml", tc.config)
		s, _ := projectServer(t)
		uri := pathToURI(filepath.Join(base, "PACKAGE"))
		if got := editorFormat(t, s, uri, source); (got != source) != tc.formatted {
			t.Errorf("%q: formatted = %q", tc.config, got)
		}
		message := ""
		for _, d := range s.computeDiagnostics(t.Context(), uri, source) {
			if d.Code.Value == "tab-indentation" {
				message = d.Message
			}
		}
		if !strings.Contains(message, tc.message) {
			t.Errorf("%q: message %q, want %q", tc.config, message, tc.message)
		}
	}
}

// If SKY_CONFIG names a file that does not exist, the user is told, also when a JSON
// file selects the lint rules. The file names decide.
func TestDialectConfigMissingFile(t *testing.T) {
	for _, name := range []string{"gone.toml", "gone.sky"} {
		base := t.TempDir()
		t.Setenv("SKY_CONFIG", filepath.Join(base, name))
		createTestFile(t, base, ".skylint.json", "{}")
		s, out := projectServer(t)
		for range 2 {
			if got := editorDialect(t, s, filepath.Join(base, "a.bzl")); got != "bazel" {
				t.Errorf("dialect = %s", got)
			}
		}
		if got := messages(t, out); len(got) != 1 || !strings.Contains(got[0], name) || !strings.Contains(got[0], "SKY_CONFIG") {
			t.Errorf("messages = %q", got)
		}
		if class := classify(s.classifier, filepath.Join(base, "a.bzl")); !class.Unsure {
			t.Error("the dialect is certain although the file might say another one")
		}
	}
}

// Without an answer to which file applies, there may be a table that nobody read.
func TestDialectConfigSearchFails(t *testing.T) {
	base := t.TempDir()
	s, _ := projectServer(t)
	s.dialects.find = func(string) (lintconfig.Source, error) { return lintconfig.Source{}, errors.New("denied") }
	if class := classify(s.classifier, filepath.Join(base, "a.bzl")); class.Dialect != "bazel" || !class.Unsure {
		t.Errorf("%+v, want an unsure Bazel", class)
	}
}

// A broken file in a folder that nobody opened is not told.
func TestDialectConfigProblemOnlyForDocuments(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "testdata/sky.toml", "[dialect]\ndefault = \"no\"\n")
	s, out := projectServer(t)
	s.getDialectAndKind(pathToURI(filepath.Join(base, "testdata", "a.bzl")))
	editorDialect(t, s, filepath.Join(base, "a.bzl"))
	if got := messages(t, out); len(got) != 0 {
		t.Errorf("messages = %q", got)
	}
	editorDialect(t, s, filepath.Join(base, "testdata", "a.bzl"))
	if got := messages(t, out); len(got) != 1 {
		t.Errorf("messages = %q, want one", got)
	}
}

// A workspace scan classifies many files of a folder with one search on disk.
func TestDialectConfigIsLookedUpOncePerFolder(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", buck2Table)
	s, _ := projectServer(t)
	searches := 0
	find := s.dialects.find
	s.dialects.find = func(dir string) (lintconfig.Source, error) { searches++; return find(dir) }
	for range 100 {
		if got := classify(s.classifier, filepath.Join(base, "a.bzl")).Dialect; got != "buck2" {
			t.Fatal(got)
		}
		classify(s.classifier, filepath.Join(base, "x", "a.bzl"))
	}
	if searches != 2 {
		t.Errorf("%d searches, want 2", searches)
	}
}

// A request looks a folder up again when the check of another folder found that its
// file is gone.
func TestDialectConfigDeletedForAnotherFolder(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", "[dialect]\ndefault = \"starlark\"\n")
	createTestFile(t, base, "p/sky.toml", buck2Table)
	s, _ := projectServer(t)
	dialect := func() string {
		d, _ := s.getDialectAndKind(pathToURI(filepath.Join(base, "p", "x", "a.bzl")))
		return d
	}
	if got := dialect(); got != "buck2" {
		t.Fatalf("before: %s", got)
	}
	s.dialects.forDir(filepath.Join(base, "p", "y"))
	if err := os.Remove(filepath.Join(base, "p", "sky.toml")); err != nil {
		t.Fatal(err)
	}
	s.dialects.forDir(filepath.Join(base, "p", "y"))
	if got := dialect(); got != "starlark" {
		t.Errorf("after: %s, want starlark from the file above", got)
	}
}

// One file with two consequences gives one message, which names both.
func TestDialectConfigOneMessage(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for name, content := range map[string]string{
		"sky.toml":   "[zz]\n",
		"config.sky": "def configure():\n    return {\"dialect\": {}}\n",
	} {
		base := t.TempDir()
		createTestFile(t, base, name, content)
		s, out := projectServer(t)
		for _, doc := range []string{"a.bzl", "x/b.bzl", "a.bzl"} {
			editorDialect(t, s, filepath.Join(base, doc))
		}
		if got := messages(t, out); len(got) != 1 || !strings.Contains(got[0], "lint rules") || !strings.Contains(got[0], "dialects of") {
			t.Errorf("%s: messages = %q, want one about both", name, got)
		}
	}
}

// Finish a search for the old directory contents after the next request
// has already seen the new config. No scheduler timing is involved.
func TestDialectConfigChangeDuringSearch(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, ".git", "")
	createTestFile(t, base, ".buckconfig", "")
	uri := pathToURI(filepath.Join(base, "defs.bzl"))
	s, _ := projectServer(t)
	dialect := func() string { d, _ := s.getDialectAndKind(uri); return d }
	find := s.dialects.find
	first := true
	s.dialects.find = func(dir string) (lintconfig.Source, error) {
		source, err := find(dir)
		if first {
			first = false
			createTestFile(t, base, "sky.toml", "[dialect]\ndefault = \"bazel\"\n")
			s.dialects.forget()
			if got := dialect(); got != "bazel" {
				t.Fatalf("fresh search returned %q", got)
			}
		}
		return source, err
	}
	if got := dialect(); got != "bazel" {
		t.Errorf("interrupted search returned %q, want bazel", got)
	}
	if got := dialect(); got != "bazel" {
		t.Fatalf("old search restored %q after the switch to Bazel", got)
	}
}

// Requests, checks and change reports run at the same time.
func TestDialectConfigConcurrent(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", buck2Table)
	createTestFile(t, base, "bad/sky.toml", "[dialect")
	s, _ := projectServer(t)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 50 {
				if i == 0 {
					s.dialects.forget()
				}
				if got := classify(s.classifier, filepath.Join(base, "a.bzl")).Dialect; got != "buck2" {
					t.Errorf("a request sees %s", got)
				}
				if got := classify(s.classifier, filepath.Join(base, "bad", "a.bzl")).Dialect; got != "bazel" {
					t.Errorf("below the invalid file: %s", got)
				}
				s.dialects.forDir(base)
			}
		})
	}
	wg.Wait()
}

func TestBuck2ExtensionBuiltins(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "MODULE.bazel", "")
	createTestFile(t, base, "cell/.buckconfig", "")
	createTestFile(t, base, "sky.toml", "[[dialect.rules]]\npaths = [\"rules/**\"]\nuse = \"buck2\"\n")
	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)

	for _, path := range []string{"cell/defs.bzl", "rules/defs.bzl", "defs.bzl"} {
		t.Run(path, func(t *testing.T) {
			uri := pathToURI(filepath.Join(base, path))
			buck := path != "defs.bzl"
			for _, name := range []string{"bytes", "len"} {
				want := buck || name == "len"
				if got := labels(complete(t, s, uri, name[:2])); slices.Contains(got, name) != want {
					t.Errorf("completion of %s = %v, want present %v", name, got, want)
				}
				if got := hoverAt(t, s, uri, name+"()", 0, 1); strings.Contains(got, name+"(") != want {
					t.Errorf("hover on %s = %q, want builtin %v", name, got, want)
				}
				openDoc(s, uri, name+"()")
				got, err := lspCall(t, s, "textDocument/signatureHelp", protocol.SignatureHelpParams{
					TextDocumentPositionParams: protocol.TextDocumentPositionParams{
						TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
						Position:     protocol.Position{Character: uint32(len(name) + 1)},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				help, _ := got.(*protocol.SignatureHelp)
				shown := help != nil && len(help.Signatures) > 0 && strings.HasPrefix(help.Signatures[0].Label, name+"(")
				if shown != want {
					t.Errorf("signature of %s = %+v, want builtin %v", name, got, want)
				}
			}
			if got := hoverAt(t, s, uri, "bytes = 1\nbytes()", 1, 1); strings.Contains(got, "bytes(") {
				t.Errorf("shadowed bytes has builtin hover %q", got)
			}
		})
	}
}

func TestProjectBazelPin(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	for dir, pin := range map[string]string{
		"old": "8.0.0", "backport": "7.7.0", "new": "9.0.0",
		"old/nested": "8.9.0", "old/unpinned": "",
	} {
		createTestFile(t, base, dir+"/MODULE.bazel", "")
		if pin != "" {
			createTestFile(t, base, dir+"/.bazelversion", pin+"\n")
		}
	}
	createTestFile(t, base, "old/cell/.buckconfig", "")
	createTestFile(t, base, "old/cell/.bazelversion", "9.0.0")
	createTestFile(t, base, "old/mixed/.buckconfig", "")
	createTestFile(t, base, "old/mixed/MODULE.bazel", "")
	createTestFile(t, base, "old/mixed/.bazelversion", "8.9.0")
	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)
	uri := func(name string) string { return pathToURI(filepath.Join(base, name)) }
	signature := func(path, call string) string {
		t.Helper()
		result, err := lspCall(t, s, "textDocument/signatureHelp", protocol.SignatureHelpParams{
			TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: uri(path)},
				Position:     protocol.Position{Character: uint32(len(call) + 1)},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if help, _ := result.(*protocol.SignatureHelp); help != nil && len(help.Signatures) > 0 {
			return help.Signatures[0].Label
		}
		return ""
	}
	check := func(path, prefix, name string, want bool) {
		t.Helper()
		if got := labels(complete(t, s, uri(path), prefix)); slices.Contains(got, name) != want {
			t.Errorf("%s: completion of %s in %v, want %v", path, name, got, want)
		}
		call := name
		if prefix == "attr." {
			call = prefix + name
		}
		got := hoverAt(t, s, uri(path), call+"()", 0, len(prefix)+1)
		if strings.Contains(got, name+"(") != want {
			t.Errorf("%s: hover on %s = %q, want present %v", path, name, got, want)
		}
		if got := signature(path, call); strings.Contains(got, name+"(") != want {
			t.Errorf("%s: signature of %s = %q, want present %v", path, name, got, want)
		}
	}
	check("old/MODULE.bazel", "fl", "flag_alias", false)
	check("backport/MODULE.bazel", "fl", "flag_alias", true)
	check("old/unpinned/MODULE.bazel", "fl", "flag_alias", true)
	check("old/nested/pkg/defs.bzl", "attr.", "label_list_dict", false)
	check("new/defs.bzl", "attr.", "label_list_dict", true)
	check("old/cell/defs.bzl", "attr.", "label_list_dict", false)
	check("old/mixed/defs.bzl", "attr.", "label_list_dict", true)
	check("old/nested/pkg/defs.bzl", "attr.", "string", true)
	// Change only the pin on disk. Keep the same open buffer and document version.
	const path = "old/MODULE.bazel"
	got := hoverAt(t, s, uri(path), "bazel_dep()", 0, 2)
	if !strings.Contains(got, "8.0.0") || strings.Contains(got, "string | None") {
		t.Errorf("hover for 8.0.0 = %q", got)
	}
	for _, pin := range []string{"8.0.0", "8.2.0", "8.0.0", "latest"} {
		createTestFile(t, base, "old/.bazelversion", pin+"\n")
		if label := signature(path, "bazel_dep"); !strings.Contains(label, "repo_name: string") || strings.Contains(label, "string | None") != (pin != "8.0.0") {
			t.Errorf("%s: %s", pin, label)
		}
	}
	// A recognized pin must be distinguishable from a matching snapshot.
	for _, tc := range []struct {
		pin              string
		flag, none, attr bool
	}{
		{"7.0.0", false, false, false},
		{"8.6.0", true, true, false},
		{"9.0.1", true, true, true},
		{"9.3.3", true, true, true},
		{"9.4.0", true, true, true},
	} {
		createTestFile(t, base, "old/.bazelversion", tc.pin+"\n")
		check(path, "fl", "flag_alias", tc.flag)
		check("old/defs.bzl", "attr.", "label_list_dict", tc.attr)
		got := hoverAt(t, s, uri(path), "bazel_dep()", 0, 2)
		if !strings.Contains(got, "Project pin "+tc.pin+".") || strings.Contains(got, "string | None") != tc.none {
			t.Errorf("hover for %s = %q", tc.pin, got)
		}
	}
}

func TestProjectPinFallback(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "MODULE.bazel", "")
	s, _ := projectServer(t)
	uri := pathToURI(filepath.Join(base, "MODULE.bazel"))
	check := func() {
		t.Helper()
		got := hoverAt(t, s, uri, "flag_alias()", 0, 1)
		if !strings.Contains(got, "Bazel 9.0.0 snapshot") || strings.Contains(got, "Project pin") || strings.Contains(got, "untrusted") {
			t.Errorf("fallback hover = %q", got)
		}
	}
	check()
	for _, pin := range []string{"latest", "8.0.1", "9.0.2", "8.0.0\nuntrusted", "8.0.0" + strings.Repeat(" ", 256), "[untrusted](command:run)"} {
		createTestFile(t, base, ".bazelversion", pin)
		check()
	}
	pin := filepath.Join(base, ".bazelversion")
	if err := os.Remove(pin); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	createTestFile(t, outside, "pin", "8.0.0")
	if err := os.Symlink(filepath.Join(outside, "pin"), pin); err == nil {
		check()
	}
}

func TestCheckFileLooksUpConfigOnceAndDetectsLiveMarker(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	path := filepath.Join(base, "sub", "a.bzl")
	createTestFile(t, base, "sub/a.bzl", dialectSource)
	s, _ := projectServer(t)

	var lintFinds, dialectFinds atomic.Int32
	origLintFind := s.lintDrivers.find
	s.lintDrivers.find = func(dir string) (lintconfig.Source, error) {
		lintFinds.Add(1)
		return origLintFind(dir)
	}
	origDialectFind := s.dialects.find
	s.dialects.find = func(dir string) (lintconfig.Source, error) {
		dialectFinds.Add(1)
		return origDialectFind(dir)
	}

	doc := &Document{URI: pathToURI(path), Content: dialectSource}
	res1 := s.checkFile(t.Context(), doc)
	if res1.config.dialect != "bazel" {
		t.Fatalf("before marker: dialect = %q, want bazel", res1.config.dialect)
	}
	if got := lintFinds.Load(); got != 1 {
		t.Errorf("checkFile called lintDrivers.find %d times, want 1", got)
	}
	if got := dialectFinds.Load(); got != 1 {
		t.Errorf("checkFile called dialects.find %d times, want 1", got)
	}

	// Creating .buckconfig without a watched-file notification must still be
	// detected on the next check, with only one config lookup.
	createTestFile(t, base, ".buckconfig", "")
	lintFinds.Store(0)
	dialectFinds.Store(0)
	cfg := s.checkConfigFor(t.Context(), path)
	if cfg == res1.config {
		t.Fatal("checkConfigFor did not detect newly created .buckconfig marker")
	}
	res2 := s.checkFileWithConfig(t.Context(), doc, cfg)
	if res2.config.dialect != "buck2" {
		t.Fatalf("after marker: dialect = %q, want buck2", res2.config.dialect)
	}
	if got := lintFinds.Load(); got != 1 {
		t.Errorf("recheck with live marker called lintDrivers.find %d times, want 1", got)
	}
	if got := dialectFinds.Load(); got != 1 {
		t.Errorf("recheck with live marker called dialects.find %d times, want 1", got)
	}
}
