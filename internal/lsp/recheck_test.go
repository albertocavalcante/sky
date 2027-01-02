package lsp

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
)

// recheckFixture is a project with files open in an editor.
type recheckFixture struct {
	*testing.T
	server *Server
	out    *syncBuffer
	base   string
	reads  []string // files read by workspace checks since the last reset
	onRead func()   // called at each read, or nil
}

func newRecheckFixture(t *testing.T, files map[string]string) *recheckFixture {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	f := &recheckFixture{T: t, base: t.TempDir()}
	for name, src := range files {
		createTestFile(t, f.base, name, src)
	}
	f.server, f.out = projectServer(t)
	t.Cleanup(f.server.StopBackground)
	f.server.diagnosticSlots = make(chan struct{}, 1) // for reads
	f.server.wsChecker = workspacecheck.New(workspacecheck.Options{
		ReadFile: func(path string) ([]byte, error) {
			f.reads = append(f.reads, filepath.Base(path))
			if f.onRead != nil {
				f.onRead()
			}
			return f.server.workspaceCheckReadFile(path)
		},
		FileExists: f.server.hasOpenDocument,
		BuckLoads:  f.server.buckLoads,
	})
	return f
}

func (f *recheckFixture) uri(name string) string { return pathToURI(filepath.Join(f.base, name)) }

func (f *recheckFixture) send(method string, params map[string]any) {
	f.Helper()
	if _, err := lspCall(f.T, f.server, method, params); err != nil {
		f.Fatal(err)
	}
	f.wait()
}

func (f *recheckFixture) wait() {
	f.Helper()
	f.server.mu.RLock()
	var jobs []*diagnosticJob
	for _, job := range f.server.diagnosticJobs {
		jobs = append(jobs, job)
	}
	f.server.mu.RUnlock()
	for _, job := range jobs {
		waitDiagnosticTest(f.T, job.done)
	}
}

func (f *recheckFixture) open(name, text string) {
	f.Helper()
	f.send("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": f.uri(name), "version": 1, "languageId": "starlark", "text": text}})
}

func (f *recheckFixture) change(name, text string) {
	f.Helper()
	f.send("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": f.uri(name), "version": 2}, "contentChanges": []any{map[string]any{"text": text}}})
}

func (f *recheckFixture) onDocument(method, name string) {
	f.Helper()
	f.send(method, map[string]any{"textDocument": map[string]any{"uri": f.uri(name)}})
}

func (f *recheckFixture) write(name, text string) {
	f.Helper()
	if err := os.WriteFile(filepath.Join(f.base, name), []byte(text), 0o600); err != nil {
		f.Fatal(err)
	}
}

func (f *recheckFixture) result(name string) *fileResult {
	f.server.mu.RLock()
	defer f.server.mu.RUnlock()
	return f.server.fileResults[f.uri(name)]
}

// published returns the codes that the editor shows for a file.
func (f *recheckFixture) published(name string) []string {
	f.Helper()
	diags, _ := latestPublishedDiagnostics(f.T, f.out, f.uri(name))
	var codes []string
	for _, d := range diags {
		codes = append(codes, diagnosticCodeString(d.Code))
	}
	return codes
}

var recheckFiles = map[string]string{
	"MODULE.bazel": "module(name = \"demo\")\n",
	"BUILD.bazel":  "load(\":lib.bzl\", \"f\")\n\nf(name = \"x\")\n",
	"lib.bzl":      "load(\":dep.bzl\", \"D\")\n\ndef f(name):\n    \"\"\"F.\n\n    Args:\n      name: a name\n    \"\"\"\n    print(name, D)\n",
	"dep.bzl":      "D = 1\n",
	"other.bzl":    "O = 1\n",
	"sub/BUILD":    "",
	"pkg/x.bzl":    "X = 1\n", // no BUILD file
}

// An edit checks the other open files only for what the edit can change.
func TestRecheckAfterEdit(t *testing.T) {
	f := newRecheckFixture(t, recheckFiles)
	for _, name := range []string{"BUILD.bazel", "lib.bzl", "other.bzl", "sub/BUILD"} {
		f.open(name, recheckFiles[name])
	}
	build, lib := f.result("BUILD.bazel"), f.result("lib.bzl")
	if build == nil || lib == nil {
		t.Fatal("no result was kept")
	}

	f.reads = nil
	f.change("other.bzl", "O = 2\n")
	if f.result("BUILD.bazel") != build || f.result("lib.bzl") != lib {
		t.Error("an edit of other.bzl analyzed unchanged files again")
	}
	if len(f.reads) != 0 {
		t.Errorf("an edit of other.bzl read %v again", f.reads)
	}

	// Other files care only that a BUILD file exists.
	jobs := func() *diagnosticJob {
		f.server.mu.RLock()
		defer f.server.mu.RUnlock()
		return f.server.diagnosticJobs[f.uri("lib.bzl")]
	}
	before := jobs()
	f.change("sub/BUILD", "X = 1\n")
	if jobs() != before || len(f.reads) != 0 {
		t.Errorf("an edit of a BUILD file checked lib.bzl again, reads %v", f.reads)
	}

	// The part that depends on the edited file is still checked.
	f.change("lib.bzl", "G = 1\n")
	if f.result("BUILD.bazel") != build {
		t.Error("an edit of lib.bzl analyzed BUILD.bazel again")
	}
	if codes := f.published("BUILD.bazel"); !slices.Contains(codes, workspacecheck.CodeLoadMissingSymbol) {
		t.Errorf("BUILD.bazel shows %v, want a missing symbol", codes)
	}
	if f.result("lib.bzl") == lib {
		t.Error("the edited file was not analyzed again")
	}
}

// A document that was never saved has no place in a project, so edits of other files
// do not check it again.
func TestRecheckSkipsUnsavedDocument(t *testing.T) {
	f := newRecheckFixture(t, recheckFiles)
	const uri = "untitled:a.bzl"
	f.send("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "version": 1, "languageId": "starlark", "text": "A = 1\n"}})
	f.open("other.bzl", recheckFiles["other.bzl"])
	job := func() *diagnosticJob {
		f.server.mu.RLock()
		defer f.server.mu.RUnlock()
		return f.server.diagnosticJobs[uri]
	}
	before := job()
	if before == nil {
		t.Fatal("the unsaved document was not checked when it was opened")
	}
	f.change("other.bzl", "O = 2\n")
	if job() != before {
		t.Error("an edit of other.bzl checked the unsaved document again")
	}
}

// Lint rules can read other files on disk, so results are kept only while nothing
// on disk or in the configuration changed.
func TestRecheckForgetsResults(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(*recheckFixture)
	}{
		{"save", func(f *recheckFixture) { f.onDocument("textDocument/didSave", "other.bzl") }},
		{"file event", func(f *recheckFixture) {
			f.send("workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": f.uri("dep.bzl"), "type": 2}}})
		}},
		{"configuration", func(f *recheckFixture) {
			f.write("sky.toml", "[lint]\ndisable = [\"print\"]\n")
			f.send("workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": f.uri("sky.toml"), "type": 1}}})
		}},
		{"configuration without an event", func(f *recheckFixture) {
			f.write("sky.toml", "[lint]\ndisable = [\"print\"]\n")
			f.change("other.bzl", "O = 2\n")
		}},
		{"lint configuration without an event", func(f *recheckFixture) {
			f.write(".skylint.json", "{}") // does not affect dialects
			f.change("other.bzl", "O = 2\n")
		}},
		{"dialects without an event", func(f *recheckFixture) {
			f.write("deploy.pyi", "dialect(name = \"deploy\", files = [\"*.deploy\"])\nlater: int\n")
			f.change("other.bzl", "O = 2\n")
		}},
		{"marker without an event", func(f *recheckFixture) {
			f.write(".buckconfig", "")
			f.change("other.bzl", "O = 2\n")
		}},
		{"marker that another check noticed", func(f *recheckFixture) {
			f.write(".buckconfig", "")
			f.server.checkConfigFor(f.Context(), filepath.Join(f.base, "other.bzl"))
			f.change("other.bzl", "O = 2\n")
		}},
		{"conflicting marker without an event", func(f *recheckFixture) {
			f.write(".buckconfig", "")
			f.change("other.bzl", "O = 2\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := maps.Clone(recheckFiles)
			if strings.HasPrefix(tc.name, "dialects") {
				files["sky.toml"] = deployTable
				files["deploy.pyi"] = "dialect(name = \"deploy\", files = [\"*.deploy\"])\n"
			}
			if strings.HasPrefix(tc.name, "marker") {
				delete(files, "MODULE.bazel") // it would decide the dialect
			}
			f := newRecheckFixture(t, files)
			f.open("lib.bzl", recheckFiles["lib.bzl"])
			f.open("other.bzl", recheckFiles["other.bzl"])
			before := f.result("lib.bzl")
			tc.do(f)
			if after := f.result("lib.bzl"); after == nil || after == before {
				t.Error("lib.bzl was not analyzed again")
			}
		})
	}
}

// A configuration that breaks without an event is reported although the last valid
// one still applies.
func TestRecheckReportsBrokenConfig(t *testing.T) {
	files := maps.Clone(recheckFiles)
	files["sub/.skylint.json"] = "{}"
	f := newRecheckFixture(t, files)
	f.open("sub/BUILD", "")
	f.open("other.bzl", recheckFiles["other.bzl"])
	f.write("sub/.skylint.json", "{")
	f.change("other.bzl", "O = 2\n")
	if got := messages(t, f.out); len(got) != 1 || !strings.Contains(got[0], ".skylint.json") {
		t.Errorf("messages = %q, want one about .skylint.json", got)
	}
}

// An edit elsewhere can replace a full check that has not run yet. The result from
// before the event that asked for it must not be used.
func TestRecheckReplacesPendingCheck(t *testing.T) {
	f := newRecheckFixture(t, recheckFiles)
	f.open("lib.bzl", recheckFiles["lib.bzl"])
	f.open("other.bzl", recheckFiles["other.bzl"])
	before := f.result("lib.bzl")

	f.server.diagnosticSlots <- struct{}{} // hold all checks back
	f.server.mu.Lock()
	doc := f.server.documents[f.uri("lib.bzl")]
	f.server.scheduleDiagnosticsLocked(t.Context(), doc)
	f.server.recheckLocked(t.Context(), doc)
	f.server.mu.Unlock()
	<-f.server.diagnosticSlots
	f.wait()
	if after := f.result("lib.bzl"); after == nil || after == before {
		t.Error("the result from before the full check was used")
	}
}

// A check that ends after its document was closed leaves nothing behind.
func TestRecheckDropsResultOfOldCheck(t *testing.T) {
	f := newRecheckFixture(t, recheckFiles)
	reading, release := make(chan struct{}), make(chan struct{})
	f.onRead = func() {
		f.onRead = nil
		close(reading)
		<-release
	}
	uri := f.uri("lib.bzl")
	if _, err := lspCall(t, f.server, "textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "version": 1, "languageId": "starlark", "text": recheckFiles["lib.bzl"]}}); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticTest(t, reading)
	f.server.mu.RLock()
	job := f.server.diagnosticJobs[uri]
	f.server.mu.RUnlock()
	f.onDocument("textDocument/didClose", "lib.bzl")
	close(release)
	waitDiagnosticTest(t, job.done)
	if f.result("lib.bzl") != nil {
		t.Error("the result of a closed document was kept")
	}
}

// What the editor shows after each event is what a new check finds.
func TestRecheckMatchesFullCheck(t *testing.T) {
	f := newRecheckFixture(t, recheckFiles)
	open := map[string]string{}
	for i, step := range []struct{ do, name, text string }{
		{"open", "BUILD.bazel", recheckFiles["BUILD.bazel"]},
		{"open", "lib.bzl", recheckFiles["lib.bzl"]},
		{"change", "lib.bzl", "def g():\n    pass\n"},
		{"open", "dep.bzl", "D = 1\n"},
		{"change", "lib.bzl", recheckFiles["lib.bzl"]},
		{"change", "dep.bzl", "load(\":lib.bzl\", \"f\")\nD = f\n"}, // a cycle
		{"open", "sub/BUILD", ""},
		{"change", "BUILD.bazel", "load(\":dep.bzl\", \"E\")\n"},
		{"change", "dep.bzl", "E = 1\n"},
		{"close", "dep.bzl", ""}, // back to the file on disk
		{"open", "new.bzl", "N = 1\n"},
		{"change", "BUILD.bazel", "load(\":new.bzl\", \"N\")\nprint(N)\n"},
		{"close", "new.bzl", ""}, // never saved
		{"change", "lib.bzl", "load(\"//pkg:x.bzl\", \"X\")\nload(\"@tool//:t.bzl\", \"T\")\nY = [X, T]\n"},
		{"open", "pkg/BUILD", ""}, // makes pkg a package before it is saved
		{"open", "MODULE.bazel", recheckFiles["MODULE.bazel"]},
		{"change", "MODULE.bazel", recheckFiles["MODULE.bazel"] + "bazel_dep(name = \"tool\", version = \"1\", dev_dependency = True)\n"},
		{"close", "pkg/BUILD", ""},
		{"close", "MODULE.bazel", ""},
	} {
		switch step.do {
		case "open":
			f.open(step.name, step.text)
			open[step.name] = step.text
		case "change":
			f.change(step.name, step.text)
			open[step.name] = step.text
		case "close":
			f.onDocument("textDocument/didClose", step.name)
			delete(open, step.name)
		}
		for name, text := range open {
			cached := f.server.wsChecker
			f.server.wsChecker = workspacecheck.New(workspacecheck.Options{ReadFile: f.server.workspaceCheckReadFile, FileExists: f.server.hasOpenDocument})
			want := f.server.computeDiagnostics(t.Context(), f.uri(name), text)
			f.server.wsChecker = cached
			got, _ := latestPublishedDiagnostics(t, f.out, f.uri(name))
			if mustJSON(t, got) != mustJSON(t, want) && (len(got) > 0 || len(want) > 0) {
				t.Errorf("after step %d (%s %s), %s shows %s, want %s", i, step.do, step.name, name, mustJSON(t, got), mustJSON(t, want))
			}
		}
	}
}

// openDocument finds what a search through all documents finds.
func TestOpenDocument(t *testing.T) {
	f := newRecheckFixture(t, nil)
	check := func(names ...string) {
		t.Helper()
		for _, name := range names {
			path := filepath.Join(f.base, name)
			f.server.mu.RLock()
			want, _ := loadTarget(f.server.documents, path)
			f.server.mu.RUnlock()
			if got := f.server.openDocument(path); got != want {
				t.Errorf("openDocument(%s) = %v, want %v", name, got, want)
			}
		}
	}
	f.open("a b.bzl", "A = 1\n")
	check("a b.bzl", "c.bzl")
	f.open("a b.bzl", "A = 2\n") // opened twice
	f.change("a b.bzl", "A = 3\n")
	check("a b.bzl")
	// Another spelling of the same file.
	alias := pathToURI(f.base) + "/%61 b.bzl"
	f.send("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": alias, "version": 1, "languageId": "starlark", "text": ""}})
	check("a b.bzl")
	f.send("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": alias}})
	check("a b.bzl")
	f.onDocument("textDocument/didClose", "a b.bzl")
	check("a b.bzl")
	if !reflect.DeepEqual(f.server.openURIs, map[string][]string{}) || len(f.server.fileResults) != 0 {
		t.Errorf("left after closing all files: %v, %v", f.server.openURIs, f.server.fileResults)
	}
}

// BenchmarkOpenDocument looks up a path, as a workspace check does for each load.
func BenchmarkOpenDocument(b *testing.B) {
	for _, n := range []int{1, 400} {
		b.Run(fmt.Sprintf("open=%d", n), func(b *testing.B) {
			s := NewServer(nil)
			for i := range n {
				uri := fmt.Sprintf("file:///w/pkg%d/BUILD.bazel", i)
				s.documents[uri] = &Document{URI: uri}
				s.addOpenURILocked(uri)
			}
			for b.Loop() {
				if !s.hasOpenDocument("/w/pkg0/BUILD.bazel") {
					b.Fatal("not found")
				}
			}
		})
	}
}
