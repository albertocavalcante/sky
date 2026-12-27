package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// diskWorkspace opens main.bzl, which calls foo from lib.bzl on line 1.
func diskWorkspace(t *testing.T, lib string) (s *Server, root string) {
	t.Helper()
	const main = "load(\":lib.bzl\", \"foo\")\nfoo()\n"
	root = t.TempDir()
	createTestFile(t, root, "main.bzl", main)
	if lib != "" {
		createTestFile(t, root, "lib.bzl", lib)
	}
	s = openFolders(t, pathToURI(root))
	openDoc(s, pathToURI(filepath.Join(root, "main.bzl")), main)
	return s, root
}

// wantDefinition checks where the definition of foo is, as "file:line".
func wantDefinition(t *testing.T, s *Server, root, step, want string) {
	t.Helper()
	locs, _ := callLSP(t, s, "textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": pathToURI(filepath.Join(root, "main.bzl"))},
		"position":     map[string]any{"line": 1, "character": 1},
	}).([]protocol.Location)
	got := "none"
	if len(locs) == 1 {
		got = filepath.Base(uriToPath(locs[0].Uri)) + ":" + strconv.Itoa(int(locs[0].Range.Start.Line))
	}
	if got != want {
		t.Errorf("%s: definition at %s, want %s", step, got, want)
	}
}

// Many clients send no file events, so go to definition reads its target again
// when it changed on disk.
func TestDefinitionFollowsDiskWithoutEvents(t *testing.T) {
	s, root := diskWorkspace(t, "def foo():\n    pass\n")
	lib := filepath.Join(root, "lib.bzl")
	wantDefinition(t, s, root, "indexed", "lib.bzl:0")

	createTestFile(t, root, "lib.bzl", "#\n#\n#\ndef foo():\n    pass\n")
	wantDefinition(t, s, root, "edited", "lib.bzl:3")
	callLSP(t, s, "textDocument/didSave", map[string]any{
		"textDocument": map[string]any{"uri": pathToURI(lib)}, "text": "#\n#\n#\ndef foo():\n    pass\n"})
	wantDefinition(t, s, root, "saved", "lib.bzl:3")
	createTestFile(t, root, "lib.bzl", "#\ndef foo():\n    pass\n")
	wantDefinition(t, s, root, "edited after a save", "lib.bzl:1")
	wantSymbols(t, s, "foo", "foo")

	if err := os.Remove(lib); err != nil {
		t.Fatal(err)
	}
	wantDefinition(t, s, root, "deleted", "main.bzl:0")
	wantSymbols(t, s, "foo")
	createTestFile(t, root, "lib.bzl", "#\n#\ndef foo():\n    pass\n")
	wantDefinition(t, s, root, "created again", "lib.bzl:2")
}

// A save says what the editor wrote, not what is on disk by the time of a lookup.
func TestDefinitionAfterSaveFollowsDisk(t *testing.T) {
	const old, saved = "def foo():\n    pass\n", "#\n#\ndef foo():\n    pass\n"
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, root, lib string)
		want   string
		listed bool // whether workspace/symbol still has foo after the lookup
	}{
		{"kept", func(*testing.T, string, string) {}, "lib.bzl:2", true},
		{"deleted", func(t *testing.T, _, lib string) { must(t, os.RemoveAll(filepath.Dir(lib))) }, "main.bzl:0", false},
		{"parent is a file", func(t *testing.T, root, lib string) {
			must(t, os.RemoveAll(filepath.Dir(lib)))
			createTestFile(t, root, "pkg", "")
		}, "none", false}, // the load itself no longer resolves
		{"older and shorter", func(t *testing.T, root, lib string) {
			createTestFile(t, root, "pkg/lib.bzl", old)
			must(t, os.Chtimes(lib, time.Unix(1e9, 0), time.Unix(1e9, 0)))
		}, "lib.bzl:0", true},
		{"older and as long", func(t *testing.T, root, lib string) {
			createTestFile(t, root, "pkg/lib.bzl", "#\ndef foo():\n    pass\n#\n")
			must(t, os.Chtimes(lib, time.Unix(1e9, 0), time.Unix(1e9, 0)))
		}, "lib.bzl:1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const main = "load(\"//pkg:lib.bzl\", \"foo\")\nfoo()\n"
			root := t.TempDir()
			lib := filepath.Join(root, "pkg", "lib.bzl")
			createTestFile(t, root, "main.bzl", main)
			createTestFile(t, root, "pkg/lib.bzl", old)
			s := openFolders(t, pathToURI(root))
			openDoc(s, pathToURI(filepath.Join(root, "main.bzl")), main)
			createTestFile(t, root, "pkg/lib.bzl", saved)
			callLSP(t, s, "textDocument/didSave", map[string]any{
				"textDocument": map[string]any{"uri": pathToURI(lib)}, "text": saved})
			tc.change(t, root, lib)
			wantDefinition(t, s, root, "first lookup", tc.want)
			wantDefinition(t, s, root, "second lookup", tc.want)
			if got := s.workspace.FindDefinitionInFile("foo", lib); (got != nil) != tc.listed {
				t.Errorf("index finds %v, want found %v", got, tc.listed)
			}
			if tc.listed {
				wantSymbols(t, s, "foo", "foo")
			} else {
				wantSymbols(t, s, "foo")
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Each part of the comparison with the known file matters alone.
func TestDefinitionComparesWholeFileState(t *testing.T) {
	stamp := time.Unix(1_500_000_000, 0)
	for _, tc := range []struct {
		name, content, want string
		modified            time.Time
		replace             bool
	}{
		{"size", "#\n#\ndef foo():\n    pass\n", "lib.bzl:2", stamp, false},
		{"time", "#\ndef foo():\n    pass\n", "lib.bzl:1", stamp.Add(-time.Hour), false},
		{"file", "#\ndef foo():\n    pass\n", "lib.bzl:1", stamp, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, root := diskWorkspace(t, "def foo():\n    pass\n#\n")
			lib := filepath.Join(root, "lib.bzl")
			must(t, os.Chtimes(lib, stamp, stamp))
			wantDefinition(t, s, root, "before", "lib.bzl:0")
			target := lib
			if tc.replace {
				target += ".new"
			}
			must(t, os.WriteFile(target, []byte(tc.content), 0o644))
			must(t, os.Chtimes(target, tc.modified, tc.modified))
			if tc.replace {
				must(t, os.Rename(target, lib))
			}
			wantDefinition(t, s, root, "after", tc.want)
		})
	}
}

// A lookup reads only files that the scan would index.
func TestDefinitionSkipsFilesOutsideTheIndexPolicy(t *testing.T) {
	root := t.TempDir()
	w := NewWorkspaceIndex(root)
	for name, want := range map[string]bool{"a.bzl": true, ".hidden/a.bzl": false, "notes.txt": false} {
		createTestFile(t, root, name, "foo = 1\n")
		if got := w.FindDefinitionInFile("foo", filepath.Join(root, name)); (got != nil) != want {
			t.Errorf("%s: definition %v, want found %v", name, got, want)
		}
	}
	if got := len(w.Search("foo")); got != 1 {
		t.Errorf("%d symbols, want 1", got)
	}
}

func TestDefinitionFindsFileCreatedAfterScan(t *testing.T) {
	s, root := diskWorkspace(t, "")
	wantDefinition(t, s, root, "missing", "main.bzl:0")
	createTestFile(t, root, "lib.bzl", "#\ndef foo():\n    pass\n")
	wantDefinition(t, s, root, "created", "lib.bzl:1")
	wantSymbols(t, s, "foo", "foo")
}

func TestDefinitionDiskReadStaysInWorkspace(t *testing.T) {
	outside := t.TempDir()
	createTestFile(t, outside, "secret.bzl", "def foo():\n    pass\n")
	s, root := diskWorkspace(t, "")
	if err := os.Symlink(filepath.Join(outside, "secret.bzl"), filepath.Join(root, "lib.bzl")); err != nil {
		t.Skip(err)
	}
	wantDefinition(t, s, root, "link out of the folder", "none")
	wantSymbols(t, s, "foo")
}

// A refresh must not replace what a save, an event or Clear published while it
// was reading, and is not itself a change that a pending request reports.
func TestDiskRefreshLosesNoUpdate(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "lib.bzl")
	createTestFile(t, root, "lib.bzl", "old = 1\n")
	for name, update := range map[string]func(*WorkspaceIndex){
		"save":   func(w *WorkspaceIndex) { w.publishFile(path, []SymbolDef{{Name: "saved"}}, nil) },
		"delete": func(w *WorkspaceIndex) { w.remove(path) },
		"clear":  func(w *WorkspaceIndex) { w.Clear() },
		"none":   func(*WorkspaceIndex) {},
	} {
		for _, indexed := range []bool{true, false} {
			w := NewWorkspaceIndex(root)
			if indexed {
				w.publish(path, w.diskSymbols(path), nil)
			}
			before := w.snapshot()
			read, err := w.readDisk(path, indexedContent{})
			if err != nil {
				t.Fatal(err)
			}
			update(w)
			w.storeRefreshed(path, read, before)
			got := []string{}
			for _, def := range append(w.Search("saved"), w.Search("old")...) {
				got = append(got, def.Name)
			}
			want := map[string][]string{"save": {"saved"}, "delete": {}, "clear": {}, "none": {"old"}}[name]
			if !slices.Equal(got, want) {
				t.Errorf("%s, indexed %v: symbols %v, want %v", name, indexed, got, want)
			}
			if name == "none" && w.changedSince(path, before) {
				t.Error("a refresh counts as a change")
			}
		}
	}
}

// Meaningful under -race. Lookups of one target refresh it at the same time,
// and none of them looks like a change to the others.
func TestConcurrentDefinitionRefresh(t *testing.T) {
	s, root := diskWorkspace(t, "def foo():\n    pass\n")
	path := filepath.Join(root, "lib.bzl")
	for i := range 20 {
		before := s.workspace.snapshot()
		createTestFile(t, root, "lib.bzl", strings.Repeat("#\n", i+1)+"def foo():\n    pass\n")
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if loc := s.workspace.FindDefinitionInFile("foo", path); loc == nil || int(loc.Range.Start.Line) != i+1 {
					t.Errorf("definition at %v, want line %d", loc, i+1)
				}
			})
		}
		wg.Wait()
		if s.workspace.changedSince(path, before) {
			t.Error("a refresh counts as a change")
		}
	}
}

// Editors send an empty query when the symbol picker opens.
func TestWorkspaceSymbolEmptyQueryAndOrder(t *testing.T) {
	root := t.TempDir()
	var want []string
	for i := range 20 {
		n := strconv.Itoa(10 + i)
		createTestFile(t, root, "f"+n+".bzl", "z"+n+" = 1\na"+n+" = 1\n")
		want = append(want, "z"+n, "a"+n)
	}
	s := openFolders(t, pathToURI(root))
	names := func(query string) (got []string) {
		symbols, _ := callLSP(t, s, "workspace/symbol", map[string]any{"query": query}).([]protocol.SymbolInformation)
		for _, symbol := range symbols {
			got = append(got, symbol.Name)
		}
		return got
	}
	for _, query := range []string{"", "1", "1"} {
		wanted := want
		if query != "" {
			wanted = slices.DeleteFunc(slices.Clone(want), func(name string) bool { return !strings.Contains(name, query) })
		}
		if got := names(query); !slices.Equal(got, wanted) {
			t.Errorf("query %q: %v, want %v", query, got, wanted)
		}
	}

	// Only the empty query is cut.
	many := make([]SymbolDef, 2000)
	for i := range many {
		many[i].Name = "many"
	}
	s.workspace.publishFile(filepath.Join(root, "g.bzl"), many, nil)
	if got := names(""); len(got) != 1000 || got[0] != want[0] {
		t.Errorf("empty query gave %d symbols, want 1000", len(got))
	}
	if got := names("many"); len(got) != 2000 {
		t.Errorf("query gave %d symbols, want 2000", len(got))
	}
}

// Publish the startup scan between dispatch and handling without relying on
// scheduler timing. Only a real edit to the loaded file invalidates the request.
func TestDefinitionDuringInitialScan(t *testing.T) {
	for _, change := range []string{"none", "unrelated", "target"} {
		t.Run(change, func(t *testing.T) {
			root := t.TempDir()
			createTestFile(t, root, "defs.bzl", "answer = 1\n")
			s := NewServer(nil)
			s.rootURI = pathToURI(root)
			w := s.ensureWorkspace()
			scan := w.startScan()
			caller := pathToURI(filepath.Join(root, "main.bzl"))
			openDoc(s, caller, "load(\":defs.bzl\", \"answer\")\nprint(answer)\n")
			params, err := json.Marshal(protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
				TextDocument: protocol.TextDocumentIdentifier{Uri: caller}, Position: protocol.Position{Line: 1, Character: 7},
			}})
			if err != nil {
				t.Fatal(err)
			}
			req := &Request{Method: "textDocument/definition", ID: rawID(1), Params: params}
			s.PrepareRequest(req)
			target := filepath.Join(root, "defs.bzl")
			switch change {
			case "unrelated":
				w.publishFile(filepath.Join(root, "other.bzl"), nil, nil)
			case "target":
				w.publishFile(target, nil, nil)
			}
			w.build(scan)
			got, err := s.Handle(t.Context(), req)
			if change == "target" {
				if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || got != nil {
					t.Fatalf("expected ContentModified, got %v, %v", got, err)
				}
				return
			}
			locs, ok := got.([]protocol.Location)
			if err != nil || !ok || len(locs) != 1 || locs[0].Uri != pathToURI(target) {
				t.Fatalf("expected loaded definition during startup, got %v, %v", got, err)
			}
		})
	}
}
