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
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// dialectSource has a Bazel lint finding and, as Bazel's, one unknown name.
const dialectSource = `def f(name):
    """D."""
    native.java_library(name = name)

x = attrs
`

const buck2Table = `[dialect]
default = "buck2"
`

const bazelTable = `[dialect]
default = "bazel"
`

const starlarkTable = `[dialect]
default = "starlark"
`

// dialectBuildSource changes when it is formatted as Bazel's.
const dialectBuildSource = `rule(
    deps = ["//a/b:b"],
    name = "x",
)
`

func editorFormat(t *testing.T, s *Server, uri, source string) string {
	t.Helper()
	openDoc(s, uri, source)
	edits, err := lspCall(t, s, "textDocument/formatting", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range edits.([]protocol.TextEdit) {
		source = edit.NewText
	}
	return source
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

func serverDialect(s *Server, path string) string {
	d, _ := s.getDialectAndKind(pathToURI(path))
	return d
}

func signatureLabel(t *testing.T, s *Server, uri string, char uint32) string {
	t.Helper()
	result, err := lspCall(t, s, "textDocument/signatureHelp", protocol.SignatureHelpParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
			Position:     protocol.Position{Character: char},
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

func runSkyTool(
	t *testing.T,
	run func(context.Context, []string, io.Reader, io.Writer, io.Writer) int,
	args ...string,
) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), args, nil, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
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

	reasonDiff := cmp.Diff(resolved(want.Reason), resolved(d.Reason))
	if d.Dialect != want.Dialect || reasonDiff != "" {
		t.Errorf("%s: %s because of %+v, the editor: %s because of %+v\n%s", tool, d.Dialect, d.Reason, want.Dialect, want.Reason, reasonDiff)
	}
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

// A global that is set twice gets one message: an error where the host rejects the
// file, skylint's warning where it is allowed, and nothing in the files of Buck2.
func TestRedefinedVariableInTheEditor(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	src := dedent(`
		VERSION = "1"
		VERSION = "2"
	`)

	cases := []struct {
		file string
		want []string
	}{
		{file: "BUCK", want: nil},
		{file: "q.bxl", want: nil},
		{file: "BUILD", want: []string{"redefined-variable"}},
		{file: "defs.bzl", want: []string{"resolve-error"}},
		{file: "a.star", want: []string{"resolve-error"}},
	}

	for _, tc := range cases {
		s, _ := projectServer(t)
		uri := pathToURI(filepath.Join(t.TempDir(), tc.file))

		var got []string
		for _, d := range s.computeDiagnostics(t.Context(), uri, src) {
			if d.Range.Start.Line == 1 {
				got = append(got, fmt.Sprint(d.Code.Value))
			}
		}

		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("%s diagnostics mismatch (-want +got):\n%s", tc.file, diff)
		}
	}
}

// The editor and the commands take a file for the same dialect.
func TestDialectConfigMatchesCommands(t *testing.T) {
	rules := dedent(`
		[[dialect.rules]]
		paths = ["pkg/lib"]
		use = "buck2"
	`)
	ruleOverDefault := dedent(`
		[dialect]
		default = "buck2"
		[[dialect.rules]]
		paths = ["**/lib/**"]
		use = "bazel"
	`)

	cases := []struct {
		name  string
		files map[string]string
		env   string
		want  string // of pkg/a.bzl and of pkg/lib/a.bzl
	}{
		{
			name: "no file",
			want: "bazel bazel",
		},
		{
			name:  "default",
			files: map[string]string{"sky.toml": buck2Table},
			want:  "buck2 buck2",
		},
		{
			name:  "rule relative to the file",
			files: map[string]string{"sky.toml": rules},
			want:  "bazel buck2",
		},
		{
			name:  "rule over default",
			files: map[string]string{"sky.toml": ruleOverDefault},
			want:  "buck2 bazel",
		},
		{
			name: "JSON selects the rules",
			files: map[string]string{
				"sky.toml":          rules,
				"pkg/.skylint.json": "{}",
			},
			want: "bazel buck2",
		},
		{
			name: "nearest file",
			files: map[string]string{
				"sky.toml":     buck2Table,
				"pkg/sky.toml": "",
			},
			want: "bazel bazel",
		},
		{
			name:  "marker",
			files: map[string]string{".buckconfig": ""},
			want:  "buck2 buck2",
		},
		{
			name: "nearest marker",
			files: map[string]string{
				".buckconfig":       "",
				"pkg/lib/WORKSPACE": "",
			},
			want: "buck2 bazel",
		},
		{
			name: "two markers",
			files: map[string]string{
				".buckconfig":  "",
				"MODULE.bazel": "",
			},
			want: "bazel bazel",
		},
		{
			name: "table over marker",
			files: map[string]string{
				"sky.toml":           rules,
				"MODULE.bazel":       "",
				"pkg/lib/REPO.bazel": "",
			},
			want: "bazel buck2",
		},
		{
			name: "environment",
			files: map[string]string{
				"env/x.toml": buck2Table,
				"sky.toml":   "",
			},
			env:  "env/x.toml",
			want: "buck2 buck2",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}
			writeFiles(t, base, tc.files)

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

				_, lintJSON, _ := runSkyTool(t, skylint.RunWithIO, "--format=json", path)
				sameReason(t, "skylint", class, []byte(lintJSON))

				_, checkJSON, _ := runSkyTool(t, skycheck.RunWithIO, "--json", path)
				sameReason(t, "skycheck", class, []byte(checkJSON))

				_, checkOut, _ := runSkyTool(t, skycheck.RunWithIO, "a.bzl")
				checkBazel := strings.Contains(checkOut, "undefined: attrs")
				command = append(command, dialectOf(t, path, lint, checkBazel))

				// Formatting shows the dialect only in build files.
				build := filepath.Join(filepath.Dir(path), "BUILD")
				createTestFile(t, filepath.Dir(build), "BUILD", dialectBuildSource)
				_, fmtOut, _ := runSkyTool(t, skyfmt.RunWithIO, "BUILD")
				formatted := editorFormat(t, s, pathToURI(build), dialectBuildSource)
				if formatted != fmtOut {
					t.Errorf("%s: the editor formats\n%s, skyfmt\n%s", build, formatted, fmtOut)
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

	cases := []struct {
		name string
		want string
	}{
		{name: "new/a.bzl", want: "buck2"},
		{name: "MODULE.bazel", want: "bazel"},
		{name: "BUILD", want: "buck2"},
	}

	for _, tc := range cases {
		path := filepath.Join(base, tc.name) // the file and new/ do not exist
		if got := serverDialect(s, path); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
		if got := classify(s.ensureWorkspace().classifier, path).Dialect; got != tc.want {
			t.Errorf("%s in the index: %s, want %s", tc.name, got, tc.want)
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
	writeFiles(t, base, map[string]string{
		"MODULE.bazel":           "",
		"cell/.buckconfig":       "",
		"cell/nested/REPO.bazel": "",
		"mixed/.buckconfig":      "",
		"mixed/MODULE.bazel":     "",
		"mixed/sky.toml":         buck2Table,
	})
	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)

	cases := []struct {
		path  string
		bazel bool
	}{
		{path: "defs.bzl", bazel: true},
		{path: "cell/defs.bzl", bazel: false},
		{path: "cell/nested/defs.bzl", bazel: true},
		{path: "mixed/defs.bzl", bazel: false},
	}

	for _, tc := range cases {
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
	starlarkConfig := func(section string) string {
		return fmt.Sprintf(dedent(`
			def configure():
			    return {%q: {}}
		`), section)
	}

	cases := []struct {
		name    string
		content string
		markers []string
		want    int
	}{
		{
			name: "sky.toml",
			want: 1,
		},
		{
			name:    "sky.toml",
			content: buck2Table,
			want:    0,
		},
		{
			name:    "sky.toml",
			markers: []string{".buckconfig"},
			want:    0,
		},
		{
			name:    "sky.toml",
			markers: []string{"MODULE.bazel"},
			want:    1,
		},
		// Two markers leave it open, until the table says it.
		{
			name:    "sky.toml",
			markers: []string{".buckconfig", "MODULE.bazel"},
			want:    0,
		},
		{
			name:    "sky.toml",
			content: bazelTable,
			markers: []string{".buckconfig", "MODULE.bazel"},
			want:    1,
		},
		// A table that cannot be used might say Buck2.
		{
			name:    "sky.toml",
			content: "[dialect",
			markers: []string{"MODULE.bazel"},
			want:    0,
		},
		{
			name:    "sky.toml",
			content: bazelTable + strings.Repeat("#", maxConfigBytes),
			want:    0,
		},
		{
			name:    "config.sky",
			content: starlarkConfig("dialect"),
			want:    0,
		},
		{
			name:    "config.sky",
			content: starlarkConfig("lint"),
			want:    1,
		},
		{
			name:    "config.sky",
			content: strings.Repeat("#", maxConfigBytes+1),
			want:    0,
		},
	}

	for _, tc := range cases {
		config := tc.name + " " + tc.content[:min(len(tc.content), 60)] + strings.Join(tc.markers, " ")
		base := t.TempDir()
		createTestFile(t, base, tc.name, tc.content)
		for _, name := range tc.markers {
			createTestFile(t, base, name, "")
		}

		s, _ := projectServer(t)
		s.rootURI = pathToURI(base) // there are no fixes outside the opened folder
		uri := pathToURI(filepath.Join(base, "BUILD"))
		openDoc(s, uri, buildtoolsLintSource)

		actions := requestCodeActions(t, s, uri, protocol.Range{End: protocol.Position{Line: 1}})
		if len(actions) != tc.want {
			t.Errorf("config %q: %d actions, want %d: %+v", config, len(actions), tc.want, actions)
		}

		found := false
		for _, d := range s.computeDiagnostics(t.Context(), uri, buildtoolsLintSource) {
			found = found || strings.HasPrefix(fmt.Sprint(d.Code.Value), "native-")
		}
		buck2 := tc.content == buck2Table || len(tc.markers) == 1 && tc.markers[0] == ".buckconfig"
		if found == buck2 {
			t.Errorf("config %q: finding shown: %v", config, found)
		}
	}
}

// With lint rules from JSON, skylint does not run a Starlark config and goes on without
// the file that SKY_CONFIG names. Then it applies a fix that adds a load exactly when the editor offers it.
func TestDialectConfigFixesMatchSkylint(t *testing.T) {
	table := dedent(`
		def configure():
		    return {"dialect": {"default": "buck2"}}
	`)
	emptyConfigure := dedent(`
		def configure():
		    return {}
	`)

	cases := []struct {
		name  string
		env   string // the value of SKY_CONFIG
		files map[string]string
		fixed bool
		told  string // in the note about fixes
	}{
		{
			name: "SKY_CONFIG names no file",
			env:  "gone.toml",
			told: "SKY_CONFIG names",
		},
		{
			name: "SKY_CONFIG names no Starlark file",
			env:  "gone.sky",
			told: "SKY_CONFIG names",
		},
		{
			name:  "SKY_CONFIG names a directory",
			env:   "dir.toml",
			files: map[string]string{"dir.toml/x": ""},
			told:  "SKY_CONFIG names",
		},
		{
			name:  "SKY_CONFIG names another format",
			env:   "x.yaml",
			files: map[string]string{"x.yaml": ""},
			told:  "SKY_CONFIG names",
		},
		{
			name:  "SKY_CONFIG names a table",
			env:   "x.toml",
			files: map[string]string{"x.toml": bazelTable},
			fixed: true,
		},
		{
			name:  "no table",
			files: map[string]string{"config.sky": emptyConfigure},
			fixed: true,
		},
		{
			name:  "table",
			files: map[string]string{"config.sky": table},
			told:  "config.sky",
		},
		{
			name:  "table in sky.star",
			files: map[string]string{"sky.star": table},
			told:  "sky.star",
		},
		{
			name: "table and a marker",
			files: map[string]string{
				"config.sky":   table,
				"MODULE.bazel": "",
			},
			told: "config.sky",
		},
		{
			name: "table and two markers",
			files: map[string]string{
				"config.sky":   table,
				"MODULE.bazel": "",
				".buckconfig":  "",
			},
			told: "config.sky",
		},
		{
			name: "sky.toml beside it",
			files: map[string]string{
				"config.sky": table,
				"sky.toml":   bazelTable,
			},
			fixed: true,
		},
		{
			name: "empty sky.toml beside it",
			files: map[string]string{
				"config.sky": table,
				"sky.toml":   "",
			},
			fixed: true,
		},
	}

	unusedLoad := dedent(`
		load(":t.bzl", "unused")

		X = 1
	`)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Chdir(base)
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}

			writeFiles(t, base, tc.files)
			writeFiles(t, base, map[string]string{
				".skylint.json": "{}",
				"BUILD":         buildtoolsLintSource,
				"a.bzl":         unusedLoad,
			})

			s, _ := projectServer(t)
			s.rootURI = pathToURI(base)
			uri := pathToURI(filepath.Join(base, "BUILD"))
			openDoc(s, uri, buildtoolsLintSource)
			offered := len(requestCodeActions(t, s, uri, protocol.Range{End: protocol.Position{Line: 1}})) > 0

			lint := func(args ...string) (string, string) {
				code, stdout, stderr := runSkyTool(t, skylint.RunWithIO, append(args, "BUILD")...)
				if code == 1 {
					t.Errorf("skylint %q failed: %s", args, stderr)
				}
				return stdout, stderr
			}

			// The other fix that needs a certain dialect removes a load.
			loadURI := pathToURI(filepath.Join(base, "a.bzl"))
			openDoc(s, loadURI, unusedLoad)
			removal := len(requestCodeActions(t, s, loadURI, protocol.Range{End: protocol.Position{Line: 1}})) > 0
			_, loadDiff, loadErrs := runSkyTool(t, skylint.RunWithIO, "--fix", "--diff", "a.bzl")
			if removed := strings.Contains(loadDiff, "-load("); removed != tc.fixed || removal != tc.fixed {
				t.Errorf("skylint removes the load: %v, the editor offers it: %v, want %v\n%s", removed, removal, tc.fixed, loadErrs)
			}

			diff, stderr := lint("--fix", "--diff")
			if fixed := strings.Contains(diff, "+load("); fixed != tc.fixed || offered != tc.fixed {
				t.Errorf("skylint fixes: %v, the editor offers: %v, want %v\n%s", fixed, offered, tc.fixed, stderr)
			}

			const note = "fix(es) for Bazel not applied: "
			noteCountOK := (strings.Count(stderr, note) == 1) == (tc.told != "")
			noteReasonOK := tc.told == "" || strings.Contains(stderr, tc.told+" may say")
			if !noteCountOK || !noteReasonOK {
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
	source := dedent(`
		"""D."""

		load(":t.bzl", "T")

		def f(x: list[T]) -> str | None:
		    """D."""
		    return x
	`)
	const notAllowed = "type annotations are not allowed"

	buck2Rules := dedent(`
		[[dialect.rules]]
		paths = ["*.bzl"]
		use = "buck2"
	`)

	cases := []struct {
		name     string
		content  string
		accepted bool
	}{
		{name: "sky.toml", content: buck2Table, accepted: true},
		{name: "sky.toml", content: buck2Rules, accepted: true},
		{name: ".buckconfig", content: "", accepted: true},
		{name: "MODULE.bazel", content: "", accepted: true},
		{name: "sky.toml", content: "", accepted: true},
		{name: "sky.toml", content: starlarkTable, accepted: false},
	}

	for _, tc := range cases {
		t.Run(tc.name+" "+tc.content, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			base := t.TempDir()
			t.Chdir(base)
			writeFiles(t, base, map[string]string{
				tc.name:       tc.content,
				"BUILD.bazel": "",
				"t.bzl":       "T = 1\n",
				"a.bzl":       source,
			})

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

	if got := serverDialect(s, path); got != "bazel" {
		t.Fatalf("without a file: %s", got)
	}

	createTestFile(t, base, "sky.toml", buck2Table)
	if got := editorDialect(t, s, path); got != "buck2" || serverDialect(s, path) != got {
		t.Errorf("new file: diagnostics %s, others %s", got, serverDialect(s, path))
	}

	createTestFile(t, base, "sky.toml", starlarkTable)
	s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "other.bzl")), "")
	if got := serverDialect(s, path); got != "starlark" {
		t.Errorf("a check in another folder read the new content, but this one has %s", got)
	}

	for _, method := range []string{"workspace/didChangeWatchedFiles", "textDocument/didSave"} {
		// The file in sub/ is new, so what was stored for sub/ is wrong.
		createTestFile(t, base, "sub/sky.toml", buck2Table)
		config := pathToURI(filepath.Join(base, "sub", "sky.toml"))
		notify := func() {
			t.Helper()
			params := map[string]any{
				"changes":      []map[string]any{{"uri": config, "type": 1}},
				"textDocument": map[string]any{"uri": config},
			}
			if _, err := lspCall(t, s, method, params); err != nil {
				t.Fatal(err)
			}
		}

		notify()
		if got := serverDialect(s, path); got != "buck2" {
			t.Errorf("%s: %s, want buck2", method, got)
		}

		if err := os.Remove(filepath.Join(base, "sub", "sky.toml")); err != nil {
			t.Fatal(err)
		}
		notify()
		if got := serverDialect(s, path); got != "starlark" {
			t.Errorf("%s after the removal: %s, want starlark", method, got)
		}
	}
}

// The editor never runs a Starlark config. It says so once if dialects are lost.
func TestDialectConfigDoesNotRunStarlark(t *testing.T) {
	table := dedent(`
		def configure():
		    return {"dialect": {"default": "buck2"}}
	`)
	endless := dedent(`
		def configure():
		    for _ in range(1000000000):
		        pass
	`)

	cases := []struct {
		name  string
		files map[string]string
		told  bool
		want  string
	}{
		{
			name:  "table",
			files: map[string]string{"config.sky": table},
			told:  true,
			want:  "bazel",
		},
		{
			name:  "table in sky.star",
			files: map[string]string{"sky.star": table},
			told:  true,
			want:  "bazel",
		},
		{
			name:  "no table",
			files: map[string]string{"config.sky": endless},
			told:  false,
			want:  "bazel",
		},
		{
			name: "sky.toml beside it",
			files: map[string]string{
				"config.sky": table,
				"sky.toml":   buck2Table,
			},
			told: false,
			want: "buck2",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SKY_CONFIG", "")
			base := t.TempDir()
			writeFiles(t, base, tc.files)
			createTestFile(t, base, ".skylint.json", "{}") // no message about lint rules
			s, out := projectServer(t)

			for _, name := range []string{"a.bzl", "x/b.bzl", "a.bzl"} {
				if got := editorDialect(t, s, filepath.Join(base, name)); got != tc.want {
					t.Errorf("%s: %s, want %s", name, got, tc.want)
				}
			}

			got := messages(t, out)
			warned := len(got) == 1 && strings.Contains(got[0], "does not use the dialects of "+base)
			if tc.told != warned || (!tc.told && len(got) != 0) {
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

	steps := []struct {
		config string
		want   int
	}{
		{config: bazelTable, want: 1},
		{config: "[dialect", want: 0},
		// Trailing space ensures a content change from step 0.
		{config: "[dialect]\ndefault = \"bazel\" \n", want: 1},
	}

	for _, step := range steps {
		createTestFile(t, base, "sky.toml", step.config)
		s.computeDiagnostics(t.Context(), uri, buildtoolsLintSource)
		actions := requestCodeActions(t, s, uri, protocol.Range{End: protocol.Position{Line: 1}})
		if len(actions) != step.want {
			t.Errorf("%q: %d actions, want %d", step.config, len(actions), step.want)
		}
	}
}

// A marker counts at the next check of a document, and at once when it is reported.
func TestDialectMarkerReload(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	path := filepath.Join(base, "sub", "a.bzl")
	s, _ := projectServer(t)

	if got := serverDialect(s, path); got != "bazel" {
		t.Fatalf("without a marker: %s", got)
	}

	createTestFile(t, base, ".buckconfig", "")
	if got := serverDialect(s, path); got != "bazel" {
		t.Errorf("a request looked at the disk again: %s", got)
	}
	if got := editorDialect(t, s, path); got != "buck2" || serverDialect(s, path) != got {
		t.Errorf("new marker: diagnostics %s, others %s", got, serverDialect(s, path))
	}

	markerPath := filepath.Join(base, ".buckconfig")
	if err := os.Remove(markerPath); err != nil {
		t.Fatal(err)
	}
	sendFileEvents(t, s, 3, markerPath)

	if got := serverDialect(s, path); got != "bazel" {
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

	steps := []struct {
		config  string
		want    string
		message string
	}{
		{
			config: dedent(`
				[dialect]
				default = "buck3"
			`),
			want:    "bazel",
			message: "until this is fixed. config",
		},
		{
			config: buck2Table,
			want:   "buck2",
		},
		{
			config:  "[dialect",
			want:    "buck2",
			message: "keeps the last valid ones",
		},
		{
			config: dedent(`
				[[dialect.rules]]
				paths = ["BUCK"]
				use = "bazel"
			`),
			want:    "buck2",
			message: "would do nothing",
		},
		{
			config:  strings.Repeat("#", maxConfigBytes+1),
			want:    "buck2",
			message: "too large",
		},
		{
			config: "",
			want:   "bazel",
		},
	}

	told := 0
	configPath := filepath.Join(base, "sky.toml")
	for _, step := range steps {
		createTestFile(t, base, "sky.toml", step.config)
		for _, name := range []string{"a.bzl", "x/b.bzl", "a.bzl"} {
			// Another request may read the file first. It must not swallow the message.
			filePath := filepath.Join(base, name)
			if got := serverDialect(s, filePath); name == "x/b.bzl" && got != step.want {
				t.Errorf("%.40q: request sees %s, want %s", step.config, got, step.want)
			}
			if got := editorDialect(t, s, filePath); got != step.want {
				t.Errorf("%.40q: %s is %s, want %s", step.config, name, got, step.want)
			}
		}

		if step.message != "" {
			told++
		}
		got := messages(t, out)
		missingText := step.message != "" && (!strings.Contains(got[told-1], step.message) || !strings.Contains(got[told-1], configPath))
		if len(got) != told || missingText {
			t.Fatalf("%.40q: messages = %q, want %d, the last with %q", step.config, got, told, step.message)
		}
	}
}

// The editor formats nothing where skyfmt refuses to: with a table that was never
// valid. After a valid one, that one stays in use.
func TestDialectConfigInvalidFormatting(t *testing.T) {
	invalid := dedent(`
		[dialect]
		default = "no"
	`)
	starlark := dedent(`
		def configure():
		    return {"dialect": {}}
	`)
	bazelForm := func(text string) bool {
		return strings.Contains(text, `["//a/b"]`)
	}

	cases := []struct {
		name     string
		env      string
		file     string
		content  string
		formats  bool
		messages int
	}{
		{
			name:     "never valid",
			file:     "sky.toml",
			content:  invalid,
			formats:  false,
			messages: 1,
		},
		{
			name:     "too large",
			file:     "sky.toml",
			content:  strings.Repeat("#", maxConfigBytes+1),
			formats:  false,
			messages: 1,
		},
		{
			name:     "missing file",
			env:      "gone.toml",
			file:     "sky.toml",
			formats:  false,
			messages: 1,
		},
		{
			name:     "missing Starlark file",
			env:      "gone.sky",
			file:     "sky.toml",
			formats:  false,
			messages: 1,
		},
		{
			name:     "a directory",
			env:      "dir.toml",
			file:     "dir.toml/x",
			formats:  false,
			messages: 1,
		},
		{
			name:     "another format",
			env:      "x.yaml",
			file:     "x.yaml",
			formats:  false,
			messages: 1,
		},
		{
			name:     "no table",
			file:     "sky.toml",
			formats:  true,
			messages: 0,
		},
		{
			name:     "Starlark that is not run",
			file:     "config.sky",
			content:  starlark,
			formats:  true,
			messages: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("SKY_CONFIG", "")
			if tc.env != "" {
				t.Setenv("SKY_CONFIG", filepath.Join(base, tc.env))
			}

			writeFiles(t, base, map[string]string{
				tc.file:       tc.content,
				"BUILD.bazel": dialectBuildSource,
			})
			t.Chdir(base)
			s, out := projectServer(t)

			for _, name := range []string{"BUILD", "BUILD.bazel"} {
				uri := pathToURI(filepath.Join(base, name))
				s.computeDiagnostics(t.Context(), uri, dialectBuildSource)
				got := editorFormat(t, s, uri, dialectBuildSource)
				if bazelForm(got) != tc.formats || (!tc.formats && got != dialectBuildSource) {
					t.Errorf("%s: formatted = %s", name, got)
				}
			}

			if got := messages(t, out); len(got) != tc.messages {
				t.Errorf("messages = %q, want %d", got, tc.messages)
			}

			// The editor refuses files that are larger than those of a command.
			code, stdout, stderr := runSkyTool(t, skyfmt.RunWithIO, "BUILD.bazel")
			if tc.name != "too large" && ((code == 0) != tc.formats || bazelForm(stdout) != tc.formats) {
				t.Errorf("skyfmt: code %d, %s%s", code, stdout, stderr)
			}
		})
	}
}

func TestDialectConfigFormattingKeepsTheLastTable(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	s, _ := projectServer(t)
	uri := pathToURI(filepath.Join(base, "BUILD"))

	steps := []struct {
		config string
		bazel  bool
	}{
		{config: bazelTable, bazel: true},
		{config: "[dialect", bazel: true},
		{config: buck2Table, bazel: false},
	}

	for _, step := range steps {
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

	cases := []struct {
		config    string
		message   string
		formatted bool
	}{
		{config: "", message: "cleans only", formatted: true},
		{config: buck2Table, message: "changes nothing", formatted: false},
	}

	for _, tc := range cases {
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

		target := filepath.Join(base, "a.bzl")
		for range 2 {
			if got := editorDialect(t, s, target); got != "bazel" {
				t.Errorf("dialect = %s", got)
			}
		}

		got := messages(t, out)
		if len(got) != 1 || !strings.Contains(got[0], name) || !strings.Contains(got[0], "SKY_CONFIG") {
			t.Errorf("messages = %q", got)
		}
		if class := classify(s.classifier, target); !class.Unsure {
			t.Error("the dialect is certain although the file might say another one")
		}
	}
}

// Without an answer to which file applies, there may be a table that nobody read.
func TestDialectConfigSearchFails(t *testing.T) {
	base := t.TempDir()
	s, _ := projectServer(t)
	s.dialects.find = func(string) (lintconfig.Source, error) {
		return lintconfig.Source{}, errors.New("denied")
	}

	if class := classify(s.classifier, filepath.Join(base, "a.bzl")); class.Dialect != "bazel" || !class.Unsure {
		t.Errorf("%+v, want an unsure Bazel", class)
	}
}

// A broken file in a folder that nobody opened is not told.
func TestDialectConfigProblemOnlyForDocuments(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "testdata/sky.toml", dedent(`
		[dialect]
		default = "no"
	`))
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
	s.dialects.find = func(dir string) (lintconfig.Source, error) {
		searches++
		return find(dir)
	}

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
	writeFiles(t, base, map[string]string{
		"sky.toml":   starlarkTable,
		"p/sky.toml": buck2Table,
	})
	s, _ := projectServer(t)
	target := filepath.Join(base, "p", "x", "a.bzl")

	if got := serverDialect(s, target); got != "buck2" {
		t.Fatalf("before: %s", got)
	}

	s.dialects.forDir(filepath.Join(base, "p", "y"))
	if err := os.Remove(filepath.Join(base, "p", "sky.toml")); err != nil {
		t.Fatal(err)
	}
	s.dialects.forDir(filepath.Join(base, "p", "y"))

	if got := serverDialect(s, target); got != "starlark" {
		t.Errorf("after: %s, want starlark from the file above", got)
	}
}

// One file with two consequences gives one message, which names both.
func TestDialectConfigOneMessage(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")

	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "sky.toml",
			content: "[zz]\n",
		},
		{
			name: "config.sky",
			content: dedent(`
				def configure():
				    return {"dialect": {}}
			`),
		},
	}

	for _, tc := range cases {
		base := t.TempDir()
		createTestFile(t, base, tc.name, tc.content)
		s, out := projectServer(t)

		for _, doc := range []string{"a.bzl", "x/b.bzl", "a.bzl"} {
			editorDialect(t, s, filepath.Join(base, doc))
		}

		got := messages(t, out)
		if len(got) != 1 || !strings.Contains(got[0], "lint rules") || !strings.Contains(got[0], "dialects of") {
			t.Errorf("%s: messages = %q, want one about both", tc.name, got)
		}
	}
}

// Finish a search for the old directory contents after the next request
// has already seen the new config. No scheduler timing is involved.
func TestDialectConfigChangeDuringSearch(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	writeFiles(t, base, map[string]string{
		".git":        "",
		".buckconfig": "",
	})
	path := filepath.Join(base, "defs.bzl")
	s, _ := projectServer(t)

	find := s.dialects.find
	first := true
	s.dialects.find = func(dir string) (lintconfig.Source, error) {
		source, err := find(dir)
		if first {
			first = false
			createTestFile(t, base, "sky.toml", bazelTable)
			s.dialects.forget()
			if got := serverDialect(s, path); got != "bazel" {
				t.Fatalf("fresh search returned %q", got)
			}
		}
		return source, err
	}

	if got := serverDialect(s, path); got != "bazel" {
		t.Errorf("interrupted search returned %q, want bazel", got)
	}
	if got := serverDialect(s, path); got != "bazel" {
		t.Fatalf("old search restored %q after the switch to Bazel", got)
	}
}

// Requests, checks and change reports run at the same time.
func TestDialectConfigConcurrent(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	writeFiles(t, base, map[string]string{
		"sky.toml":     buck2Table,
		"bad/sky.toml": "[dialect",
	})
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
	writeFiles(t, base, map[string]string{
		"MODULE.bazel":     "",
		"cell/.buckconfig": "",
		"sky.toml": dedent(`
			[[dialect.rules]]
			paths = ["rules/**"]
			use = "buck2"
		`),
	})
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
				label := signatureLabel(t, s, uri, uint32(len(name)+1))
				if strings.HasPrefix(label, name+"(") != want {
					t.Errorf("signature of %s = %q, want builtin %v", name, label, want)
				}
			}

			shadowed := dedent(`
				bytes = 1
				bytes()`)
			if got := hoverAt(t, s, uri, shadowed, 1, 1); strings.Contains(got, "bytes(") {
				t.Errorf("shadowed bytes has builtin hover %q", got)
			}
		})
	}
}

func TestProjectBazelPin(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()

	pinnedDirs := []struct {
		dir string
		pin string
	}{
		{dir: "old", pin: "8.0.0"},
		{dir: "backport", pin: "7.7.0"},
		{dir: "new", pin: "9.0.0"},
		{dir: "old/nested", pin: "8.9.0"},
		{dir: "old/unpinned", pin: ""},
	}
	for _, p := range pinnedDirs {
		createTestFile(t, base, p.dir+"/MODULE.bazel", "")
		if p.pin != "" {
			createTestFile(t, base, p.dir+"/.bazelversion", p.pin+"\n")
		}
	}

	writeFiles(t, base, map[string]string{
		"old/cell/.buckconfig":    "",
		"old/cell/.bazelversion":  "9.0.0",
		"old/mixed/.buckconfig":   "",
		"old/mixed/MODULE.bazel":  "",
		"old/mixed/.bazelversion": "8.9.0",
	})

	s, _ := projectServer(t)
	s.rootURI = pathToURI(base)
	uri := func(name string) string {
		return pathToURI(filepath.Join(base, name))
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
		if label := signatureLabel(t, s, uri(path), uint32(len(call)+1)); strings.Contains(label, name+"(") != want {
			t.Errorf("%s: signature of %s = %q, want present %v", path, name, label, want)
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
	if !strings.Contains(got, "Project pin 8.0.0. This release rejects repo_name = None by default.") || strings.Contains(got, "string | None") {
		t.Errorf("hover for 8.0.0 = %q", got)
	}

	for _, pin := range []string{"8.0.0", "8.2.0", "8.0.0", "latest"} {
		createTestFile(t, base, "old/.bazelversion", pin+"\n")
		label := signatureLabel(t, s, uri(path), uint32(len("bazel_dep")+1))
		if !strings.Contains(label, "repo_name: string") || strings.Contains(label, "string | None") != (pin != "8.0.0") {
			t.Errorf("%s: %s", pin, label)
		}
	}

	// A recognized pin must be distinguishable from a matching snapshot.
	recognizedPins := []struct {
		pin  string
		flag bool
		none bool
		attr bool
	}{
		{pin: "7.0.0", flag: false, none: false, attr: false},
		{pin: "8.6.0", flag: true, none: true, attr: false},
		{pin: "8.9.0", flag: true, none: true, attr: false},
		{pin: "9.0.1", flag: true, none: true, attr: true},
		{pin: "9.3.3", flag: true, none: true, attr: true},
		{pin: "9.4.0", flag: true, none: true, attr: true},
	}

	for _, tc := range recognizedPins {
		createTestFile(t, base, "old/.bazelversion", tc.pin+"\n")
		check(path, "fl", "flag_alias", tc.flag)
		if tc.flag {
			if got := hoverAt(t, s, uri(path), "flag_alias()", 0, 1); !strings.Contains(got, "Project pin "+tc.pin+".") {
				t.Errorf("flag_alias hover for %s = %q", tc.pin, got)
			}
		}

		check("old/defs.bzl", "attr.", "label_list_dict", tc.attr)
		got := hoverAt(t, s, uri(path), "bazel_dep()", 0, 2)
		verdict := "rejects"
		if tc.none {
			verdict = "accepts"
		}
		want := "Project pin " + tc.pin + ". This release " + verdict + " repo_name = None by default."
		if !strings.Contains(got, want) || strings.Contains(got, "string | None") != tc.none {
			t.Errorf("hover for %s = %q", tc.pin, got)
		}
	}

	// A tested attribute on a different branch does not prove module calls.
	createTestFile(t, base, "old/.bazelversion", "7.7.3\n")
	if got := hoverAt(t, s, uri(path), "flag_alias()", 0, 1); !strings.Contains(got, "Unverified for the project pin 7.7.3.") {
		t.Errorf("flag_alias should retain the unverified snapshot, got %q", got)
	}
	if got := hoverAt(t, s, uri(path), "bazel_dep()", 0, 2); !strings.Contains(got, "Project pin 7.7.3. Support for repo_name = None is unverified.") || !strings.Contains(got, "string | None") {
		t.Errorf("bazel_dep should retain the unverified snapshot, got %q", got)
	}

	// Another root keeps its own release when the first root changes.
	if got := hoverAt(t, s, uri("old/nested/MODULE.bazel"), "bazel_dep()", 0, 2); !strings.Contains(got, "Project pin 8.9.0. This release accepts repo_name = None by default.") {
		t.Errorf("nested project hover = %q", got)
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
		for _, call := range []string{"flag_alias()", "bazel_dep()"} {
			got := hoverAt(t, s, uri, call, 0, 1)
			badFallback := !strings.Contains(got, "Bazel 9.0.0 snapshot") ||
				strings.Contains(got, "Project pin") ||
				strings.Contains(got, "untrusted") ||
				strings.Contains(got, "repo_name = None")
			if badFallback {
				t.Errorf("fallback hover for %s = %q", call, got)
			}
		}
	}

	check()

	invalidPins := []string{
		"latest",
		"8.0.1",
		"9.0.2",
		"8.0.0\nuntrusted",
		"8.0.0" + strings.Repeat(" ", 256),
		"[untrusted](command:run)",
	}
	for _, pin := range invalidPins {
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
