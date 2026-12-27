package lsp

import (
	"bytes"
	"encoding/json"
	stdlog "log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

// openFolders returns a server initialized with the folders and scanned.
func openFolders(t *testing.T, uris ...string) *Server {
	t.Helper()
	s := NewServer(nil)
	var folders []map[string]string
	for _, uri := range uris {
		folders = append(folders, map[string]string{"uri": uri, "name": "folder"})
	}
	callLSP(t, s, "initialize", map[string]any{"capabilities": map[string]any{}, "workspaceFolders": folders})
	s.initialized = true
	s.buildWorkspaceIndexSync()
	return s
}

func callLSP(t *testing.T, s *Server, method string, params any) any {
	t.Helper()
	got, err := tryLSP(t, s, method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return got
}

func tryLSP(t *testing.T, s *Server, method string, params any) (any, error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return s.Handle(t.Context(), &Request{Method: method, ID: rawID(1), Params: raw})
}

func sendFileEvents(t *testing.T, s *Server, kind int, paths ...string) {
	t.Helper()
	var changes []map[string]any
	for _, path := range paths {
		changes = append(changes, map[string]any{"uri": pathToURI(path), "type": kind})
	}
	callLSP(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": changes})
}

// wantSymbols checks the sorted names found, so a duplicate also fails.
func wantSymbols(t *testing.T, s *Server, query string, want ...string) {
	t.Helper()
	symbols, _ := callLSP(t, s, "workspace/symbol", map[string]any{"query": query}).([]protocol.SymbolInformation)
	var got []string
	for _, symbol := range symbols {
		got = append(got, symbol.Name)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("workspace/symbol %q = %v, want %v", query, got, want)
	}
}

func TestWorkspaceFoldersSymbols(t *testing.T) {
	base := t.TempDir()
	createTestFile(t, base, "one/a.bzl", "sym_one = 1\n")
	createTestFile(t, base, "one/sub/b.bzl", "sym_sub = 1\n")
	createTestFile(t, base, "one/.tools/c.bzl", "sym_hidden = 1\n")
	createTestFile(t, base, "one-more/d.bzl", "sym_two = 1\n")
	createTestFile(t, base, "real/e.bzl", "sym_linked = 1\n")
	if err := os.Symlink(filepath.Join(base, "real"), filepath.Join(base, "one", "link")); err != nil {
		t.Skip(err)
	}
	uri := func(name string) string { return pathToURI(filepath.Join(base, name)) }
	for _, tc := range []struct {
		name    string
		folders []string
		want    []string
	}{
		{"one folder", []string{uri("one")}, []string{"sym_one", "sym_sub"}},
		{"two folders", []string{uri("one"), uri("one-more")}, []string{"sym_one", "sym_sub", "sym_two"}},
		{"duplicate", []string{uri("one"), uri("one") + "/", uri("one")}, []string{"sym_one", "sym_sub"}},
		{"nested", []string{uri("one"), uri("one/sub")}, []string{"sym_one", "sym_sub"}},
		{"nested first", []string{uri("one/sub"), uri("one")}, []string{"sym_one", "sym_sub"}},
		{"nested hidden", []string{uri("one"), uri("one/.tools")}, []string{"sym_hidden", "sym_one", "sym_sub"}},
		{"link", []string{uri("one/link")}, []string{"sym_linked"}},
		{"nested link", []string{uri("one"), uri("one/link")}, []string{"sym_linked", "sym_one", "sym_sub"}},
		{"missing folder first", []string{uri("missing"), uri("one-more")}, []string{"sym_two"}},
		{"virtual folder first", []string{"vscode-vfs://github/a/b", uri("one-more")}, []string{"sym_two"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantSymbols(t, openFolders(t, tc.folders...), "sym_", tc.want...)
		})
	}
}

func TestWorkspaceFoldersFileEvents(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	s := openFolders(t, pathToURI(first), pathToURI(second))
	createTestFile(t, second, "disk.bzl", "sym_disk = 1\n")
	createTestFile(t, second, ".cache/private.bzl", "sym_private = 1\n")
	sendFileEvents(t, s, 1, filepath.Join(second, "disk.bzl"), filepath.Join(second, ".cache", "private.bzl"))
	callLSP(t, s, "textDocument/didSave", map[string]any{
		"textDocument": map[string]any{"uri": pathToURI(filepath.Join(second, "saved.bzl"))}, "text": "sym_saved = 1\n",
	})
	wantSymbols(t, s, "sym_", "sym_disk", "sym_saved")
	sendFileEvents(t, s, 3, filepath.Join(second, "disk.bzl"))
	wantSymbols(t, s, "sym_", "sym_saved")
}

func TestWorkspaceFoldersLoads(t *testing.T) {
	base := t.TempDir()
	createTestFile(t, base, "one/defs.bzl", "answer = 1\n")
	createTestFile(t, base, "one/only.bzl", "answer = 1\n")
	createTestFile(t, base, "two/defs.bzl", "\nanswer = 1\n")
	createTestFile(t, base, "one/sub/defs.bzl", "\n\nanswer = 1\n")
	createTestFile(t, base, "outside/defs.bzl", "answer = 1\n")
	uri := func(name string) string { return pathToURI(filepath.Join(base, name)) }
	one, two, sub := uri("one"), uri("two"), uri("one/sub")
	for _, tc := range []struct {
		name, main, module, want string
		folders                  []string
	}{
		{"label in second folder", "two/pkg/main.star", "//defs.bzl", "two/defs.bzl", []string{one, two}},
		{"label in first folder", "one/pkg/main.star", "//defs.bzl", "one/defs.bzl", []string{one, two}},
		{"nearest folder", "one/sub/main.star", "//defs.bzl", "one/sub/defs.bzl", []string{one, sub}},
		{"nearest folder first", "one/sub/main.star", "//defs.bzl", "one/sub/defs.bzl", []string{sub, one}},
		{"file of the outer folder", "one/sub/main.star", "../only.bzl", "one/only.bzl", []string{one, sub}},
		{"label of the outer folder", "one/sub/main.star", "//only.bzl", "one/only.bzl", []string{sub, one}},
		{"outside", "two/main.star", "../outside/defs.bzl", "", []string{one, two}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openFolders(t, tc.folders...)
			main := uri(tc.main)
			openDoc(s, main, "load('"+tc.module+"', 'answer')\nx = answer\n")
			links, _ := callLSP(t, s, "textDocument/documentLink", map[string]any{"textDocument": map[string]any{"uri": main}}).([]protocol.DocumentLink)
			locs, _ := callLSP(t, s, "textDocument/definition", map[string]any{
				"textDocument": map[string]any{"uri": main}, "position": map[string]any{"line": 1, "character": 5},
			}).([]protocol.Location)
			if tc.want == "" {
				if len(links) != 0 || len(locs) != 0 {
					t.Fatalf("links %v, definition %v, want none", links, locs)
				}
				return
			}
			if len(links) != 1 || links[0].Target != uri(tc.want) {
				t.Errorf("links = %v, want %s", links, tc.want)
			}
			if len(locs) != 1 || locs[0].Uri != uri(tc.want) {
				t.Errorf("definition = %v, want %s", locs, tc.want)
			}
		})
	}
}

// The rename proof has to cover every open folder, not just the one that
// holds the renamed file.
func TestWorkspaceFoldersRenameProof(t *testing.T) {
	const macro = "def macro(name):\n    return name\n"
	for _, tc := range []struct {
		name, other string // other is a file of the second folder
		unsaved     bool
		extra       string // URI of another folder
		want        bool
	}{
		{name: "unrelated folder", other: "x = 1\n", want: true},
		{name: "importer", other: "load(\"//:defs.bzl\", \"macro\")\n"},
		{name: "relative importer", other: "load(\"../one/defs.bzl\", \"macro\")\n"},
		{name: "unsaved importer", other: "load(\"//:defs.bzl\", \"macro\")\n", unsaved: true},
		{name: "unsaved unrelated", other: "x = 1\n", unsaved: true, want: true},
		{name: "unparseable file", other: "def (\n"},
		{name: "missing folder", other: "x = 1\n", extra: "file:///nonexistent/sky"},
		{name: "virtual folder", other: "x = 1\n", extra: "vscode-vfs://github/a/b"},
	} {
		for _, swap := range []bool{false, true} {
			name := tc.name
			if swap {
				name += " swapped"
			}
			t.Run(name, func(t *testing.T) {
				base := t.TempDir()
				createTestFile(t, base, "one/defs.bzl", macro)
				createTestFile(t, base, "two/defs.bzl", "y = 1\n")
				other := filepath.Join(base, "two", "other.bzl")
				if !tc.unsaved {
					createTestFile(t, base, "two/other.bzl", tc.other)
				}
				folders := []string{pathToURI(filepath.Join(base, "one")), pathToURI(filepath.Join(base, "two"))}
				if tc.extra != "" {
					folders = append(folders, tc.extra)
				}
				if swap {
					slices.Reverse(folders)
				}
				s := openFolders(t, folders...)
				uri := pathToURI(filepath.Join(base, "one", "defs.bzl"))
				openDoc(s, uri, macro)
				if tc.unsaved {
					openDoc(s, pathToURI(other), tc.other)
				}
				got, err := tryRenameParam(t, s, uri)
				if (err == nil && got != nil) != tc.want {
					t.Fatalf("rename = %v, %v; success want %v", got, err, tc.want)
				}
			})
		}
	}
}

func tryRenameParam(t *testing.T, s *Server, uri string) (any, error) {
	t.Helper()
	return tryLSP(t, s, "textDocument/rename", map[string]any{
		"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 0, "character": 11}, "newName": "label",
	})
}

func TestWorkspaceFoldersNestedRename(t *testing.T) {
	const macro = "def macro(name):\n    return name\n"
	for _, importer := range []string{"", "one/use.bzl", "one/sub/use.bzl"} {
		for _, swap := range []bool{false, true} {
			base := t.TempDir()
			createTestFile(t, base, "one/sub/defs.bzl", macro)
			createTestFile(t, base, "one/.git/objects", "load")
			createTestFile(t, base, "one/sub/.git/objects", "load")
			if importer != "" {
				createTestFile(t, base, importer, "load(\"//sub:defs.bzl\", \"macro\")\n")
			}
			folders := []string{pathToURI(filepath.Join(base, "one")), pathToURI(filepath.Join(base, "one", "sub"))}
			if swap {
				slices.Reverse(folders)
			}
			s := openFolders(t, folders...)
			uri := pathToURI(filepath.Join(base, "one", "sub", "defs.bzl"))
			openDoc(s, uri, macro)
			got, err := tryRenameParam(t, s, uri)
			if (err == nil && got != nil) != (importer == "") {
				t.Errorf("importer %q, swap %v: rename = %v, %v", importer, swap, got, err)
			}
		}
	}
}

func TestDeletedDirectoryEvents(t *testing.T) {
	setup := func(t *testing.T) (string, *Server) {
		base := t.TempDir()
		for name, symbol := range map[string]string{
			"root/pkg/lib.bzl": "sym_lib", "root/pkg/a/b/deep.bzl": "sym_deep", "root/pkg2/lib.bzl": "sym_pkg2",
			"root/BUILD/x.bzl": "sym_build", "root/.tools/x/y.bzl": "sym_tool", "root/top.bzl": "sym_top",
		} {
			createTestFile(t, base, name, symbol+" = 1\n")
		}
		return base, openFolders(t, pathToURI(filepath.Join(base, "root")), pathToURI(filepath.Join(base, "root/.tools/x")))
	}
	all := []string{"sym_build", "sym_deep", "sym_lib", "sym_pkg2", "sym_tool", "sym_top"}
	for _, tc := range []struct {
		name, path string
		gone       []string
	}{
		{"package", "root/pkg", []string{"sym_deep", "sym_lib"}},
		{"subdirectory", "root/pkg/a", []string{"sym_deep"}},
		{"Starlark file name", "root/BUILD", []string{"sym_build"}},
		{"name prefix", "root/pk", nil},
		{"other file", "root/pkg/notes.txt", nil},
		{"hidden", "root/.cache", nil},
		{"hidden above a folder", "root/.tools", []string{"sym_tool"}},
		{"outside", "other", nil},
		{"workspace folder", "root", all},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, s := setup(t)
			wantSymbols(t, s, "sym_", all...)
			sendFileEvents(t, s, 3, filepath.Join(base, tc.path))
			left := slices.DeleteFunc(slices.Clone(all), func(name string) bool { return slices.Contains(tc.gone, name) })
			wantSymbols(t, s, "sym_", left...)
		})
	}
	t.Run("event order", func(t *testing.T) {
		base, s := setup(t)
		dir, lib := filepath.Join(base, "root/pkg"), filepath.Join(base, "root/pkg/lib.bzl")
		send := func(kinds ...any) {
			var changes []map[string]any
			for i := 0; i < len(kinds); i += 2 {
				changes = append(changes, map[string]any{"uri": pathToURI(kinds[i].(string)), "type": kinds[i+1]})
			}
			callLSP(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": changes})
		}
		send(dir, 3, lib, 1)
		wantSymbols(t, s, "sym_lib", "sym_lib")
		send(lib, 2, dir, 3)
		wantSymbols(t, s, "sym_lib")
	})
}

func TestDeletedDirectoryInFlight(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "pkg/lib.bzl", "answer = 1\n")
	createTestFile(t, root, "pkg2/lib.bzl", "answer = 1\n")
	s := openFolders(t, pathToURI(root))
	pkg, lib, lib2 := filepath.Join(root, "pkg"), filepath.Join(root, "pkg/lib.bzl"), filepath.Join(root, "pkg2/lib.bzl")
	main := pathToURI(filepath.Join(root, "main.bzl"))
	openDoc(s, main, "load('//pkg:lib.bzl', 'answer')\nx = answer\n")
	params, _ := json.Marshal(map[string]any{
		"textDocument": map[string]any{"uri": main}, "position": map[string]any{"line": 1, "character": 5},
	})
	req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: params}
	s.PrepareRequest(req)
	w := s.workspace
	before, scan := w.snapshot(), w.startScan()
	if err := os.RemoveAll(pkg); err != nil {
		t.Fatal(err)
	}
	sendFileEvents(t, s, 3, pkg)

	if !w.changedSince(lib, before) || w.changedSince(lib2, before) {
		t.Error("wrong files changed since the snapshot")
	}
	if got, err := s.Handle(t.Context(), req); err == nil {
		t.Errorf("definition in a deleted directory = %v", got)
	}
	w.publishFile(lib, []SymbolDef{{Name: "answer"}}, scan)
	if len(w.Search("answer")) != 1 {
		t.Error("late scan restored a file of a deleted directory")
	}
	w.publishFile(lib, []SymbolDef{{Name: "answer"}}, w.startScan())
	if len(w.Search("answer")) != 2 {
		t.Error("later scan could not add a recreated file")
	}
}

func TestIndexFileWithBOM(t *testing.T) {
	const bom = "\ufeff"
	root := t.TempDir()
	createTestFile(t, root, "bom.bzl", bom+"def bommed():\n    pass\n")
	s := openFolders(t, pathToURI(root))
	path := filepath.Join(root, "bom.bzl")
	check := func(step string) {
		t.Helper()
		// Editors remove the mark from the text, so it takes no column.
		loc := s.workspace.FindDefinitionInFile("bommed", path)
		if loc == nil || loc.Range.Start.Character != 4 || loc.Range.End.Character != 10 {
			t.Errorf("%s: definition = %+v", step, loc)
		}
	}
	check("scan")
	sendFileEvents(t, s, 2, path)
	check("file event")
	callLSP(t, s, "textDocument/didSave", map[string]any{
		"textDocument": map[string]any{"uri": pathToURI(path)}, "text": bom + "def bommed():\n    pass\n",
	})
	check("save")
}

func TestRenameReadsFilesWithBOM(t *testing.T) {
	const macro = "def macro(name):\n    return name\n"
	for _, tc := range []struct {
		other string
		want  bool
	}{
		{"\ufeffx = 1\n", true},
		{"\ufeffload(\":defs.bzl\", \"macro\")\n", false},
	} {
		root := t.TempDir()
		createTestFile(t, root, "defs.bzl", macro)
		createTestFile(t, root, "other.bzl", tc.other)
		s := openFolders(t, pathToURI(root))
		uri := pathToURI(filepath.Join(root, "defs.bzl"))
		openDoc(s, uri, macro)
		got, err := tryRenameParam(t, s, uri)
		if (err == nil && got != nil) != tc.want {
			t.Errorf("%q: rename = %v, %v; success want %v", tc.other, got, err, tc.want)
		}
		importers := s.knownRenameImporters(t.Context(), filepath.Join(root, "defs.bzl"), "macro")
		if (len(importers) == 0) != tc.want {
			t.Errorf("%q: importers = %v", tc.other, importers)
		}
	}
}

// Lint findings that need another file must not depend on which of two nested
// folders is nearer.
func TestWorkspaceFoldersLint(t *testing.T) {
	const deprecated = "def old():\n    \"\"\"Old.\n\n    Deprecated:\n        use new.\n    \"\"\"\n    pass\n"
	const use = "load(\"//:defs.bzl\", \"old\")\n\nold()\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"marker in the outer folder", map[string]string{"MODULE.bazel": "", "defs.bzl": deprecated}, true},
		{"marker in both", map[string]string{"MODULE.bazel": "", "defs.bzl": "def old():\n    pass\n", "sub/MODULE.bazel": "", "sub/defs.bzl": deprecated}, true},
		{"inner file is not deprecated", map[string]string{"MODULE.bazel": "", "defs.bzl": deprecated, "sub/MODULE.bazel": "", "sub/defs.bzl": "def old():\n    pass\n"}, false},
	} {
		for _, swap := range []bool{false, true} {
			root := t.TempDir()
			for name, content := range tc.files {
				createTestFile(t, root, name, content)
			}
			createTestFile(t, root, "sub/u.bzl", use)
			s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), nil)
			s.rootURI, s.moreFolderURIs = pathToURI(root), []string{pathToURI(filepath.Join(root, "sub"))}
			if swap {
				s.rootURI, s.moreFolderURIs = s.moreFolderURIs[0], []string{s.rootURI}
			}
			findings, err := s.lintBuffer(filepath.Join(root, "sub", "u.bzl"), use)
			if err != nil {
				t.Fatal(err)
			}
			got := false
			for _, f := range findings {
				got = got || f.Rule == "deprecated-function"
			}
			if got != tc.want {
				t.Errorf("%s, swap %v: deprecated-function reported %v, want %v", tc.name, swap, got, tc.want)
			}
		}
	}
}

func TestNestedFolderLinkedFileEvent(t *testing.T) {
	base := t.TempDir()
	createTestFile(t, base, "n/outer.txt", "sym_outer = 1\n")
	createTestFile(t, base, "secret.txt", "sym_secret = 1\n")
	inner := filepath.Join(base, "n", "in")
	if err := os.MkdirAll(inner, 0755); err != nil {
		t.Fatal(err)
	}
	links := []string{filepath.Join(inner, "ln.bzl"), filepath.Join(inner, "escape.bzl")}
	for i, target := range []string{"../outer.txt", "../../secret.txt"} {
		if err := os.Symlink(target, links[i]); err != nil {
			t.Skip(err)
		}
	}
	s := openFolders(t, pathToURI(filepath.Join(base, "n")), pathToURI(inner))
	wantSymbols(t, s, "sym_", "sym_outer")
	sendFileEvents(t, s, 2, links...)
	wantSymbols(t, s, "sym_", "sym_outer")
}

func TestUnrelatedDeletesAreSkipped(t *testing.T) {
	base := t.TempDir()
	createTestFile(t, base, "root/a.bzl", "sym_a = 1\n")
	s := openFolders(t, pathToURI(filepath.Join(base, "root")))
	before := s.workspace.snapshot()
	sendFileEvents(t, s, 3, filepath.Join(base, "other"), filepath.Join(base, "root2", "a.bzl"))
	if s.workspace.snapshot() != before {
		t.Error("a delete outside every folder was recorded")
	}
	sendFileEvents(t, s, 3, base)
	wantSymbols(t, s, "sym_")
}

// Files of a nested folder count once toward the size limit of the proof.
func TestNestedFolderRenameSizeLimit(t *testing.T) {
	const macro = "def macro(name):\n    return name\n"
	root := t.TempDir()
	createTestFile(t, root, "defs.bzl", macro)
	for i := range 9 {
		name := "sub/" + strconv.Itoa(i) + ".txt"
		createTestFile(t, root, name, "")
		if err := os.Truncate(filepath.Join(root, name), 2<<20); err != nil {
			t.Fatal(err)
		}
	}
	s := openFolders(t, pathToURI(root), pathToURI(filepath.Join(root, "sub")))
	uri := pathToURI(filepath.Join(root, "defs.bzl"))
	openDoc(s, uri, macro)
	if got, err := tryRenameParam(t, s, uri); err != nil || got == nil {
		t.Errorf("rename = %v, %v", got, err)
	}
}

// One unreadable directory hides only its own files. Rename still refuses,
// because an importer could be in that directory.
func TestWorkspaceWithUnreadableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode 000 directories")
	}
	const macro = "def macro(name):\n    return name\n"
	root := t.TempDir()
	createTestFile(t, root, "defs.bzl", macro)
	createTestFile(t, root, "mid/hidden.bzl", "macro_hidden = 1\n")
	createTestFile(t, root, "z/b.bzl", "macro_b = 1\n")
	uri := pathToURI(filepath.Join(root, "defs.bzl"))
	locked := filepath.Join(root, "mid")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0755) })

	var log bytes.Buffer
	s := NewServerWithDialectAndLogger(nil, nil, nil, stdlog.New(&log, "", 0))
	s.rootURI, s.initialized = pathToURI(root), true
	s.buildWorkspaceIndexSync()
	wantSymbols(t, s, "macro", "macro", "macro_b")
	if !strings.Contains(log.String(), "mid: permission denied") {
		t.Errorf("the skipped directory was not logged: %s", log.String())
	}
	openDoc(s, uri, macro)
	if got, err := tryRenameParam(t, s, uri); err == nil {
		t.Errorf("rename = %v with an unreadable directory", got)
	}
	if err := os.Chmod(locked, 0755); err != nil {
		t.Fatal(err)
	}
	if got, err := tryRenameParam(t, s, uri); err != nil || got == nil {
		t.Errorf("rename = %v, %v once the directory is readable", got, err)
	}
}

func TestLoadModuleNestedBuffer(t *testing.T) {
	root := t.TempDir()
	createTestFile(t, root, "defs.bzl", "outer = 1\n")
	createTestFile(t, root, "sub/main.star", "")
	uri := func(name string) string { return pathToURI(filepath.Join(root, name)) }
	s := openFolders(t, uri("."), uri("sub"))
	caller := uri("sub/main.star")
	openDoc(s, caller, "load(\"//defs.bzl\", \"x\")\n")
	params := map[string]any{
		"textDocument": map[string]any{"uri": caller}, "position": map[string]any{"line": 0, "character": 8},
	}
	check := func(want string) {
		t.Helper()
		got, _ := callLSP(t, s, "textDocument/definition", params).([]protocol.Location)
		if len(got) != 1 || got[0].Uri != want {
			t.Errorf("module = %v, want %s", got, want)
		}
	}
	check(uri("defs.bzl"))
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: raw}
	s.PrepareRequest(req)
	openDoc(s, uri("sub/defs.bzl"), "inner = 1\n")
	got, err := s.Handle(t.Context(), req)
	if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || got != nil {
		t.Fatalf("stale outer destination: got %v, %v", got, err)
	}
	check(uri("sub/defs.bzl"))
}
