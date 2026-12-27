package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects"
)

const mappedCaller = "load(\"@lib//sub:defs.bzl\", local = \"emit\")\nlocal()\n"

func mappedProject(t *testing.T) (*Server, string) {
	t.Helper()
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".buckroot":           "",
		".buckconfig":         "[cells]\nroot = .\napp = app\ntools = tools\nvendor = vendor\n[cell_aliases]\nlib = tools\n",
		"app/.buckconfig":     "[cell_aliases]\nlib = vendor\n",
		"case/BUCK":           mappedCaller,
		"app/BUCK":            mappedCaller,
		"vendor/sub/defs.bzl": "# vendor\ndef emit(): pass\n",
		"tools/sub/defs.bzl":  "def emit(): pass\n",
		"lib/sub/defs.bzl":    "def emit(): pass\n",
		"other/MODULE.bazel":  "",
	})
	s, err := NewProjectServer(nil, dialects.NewProvider(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.initialized = true
	s.rootURI = pathToURI(root)
	s.buildWorkspaceIndexSync()
	return s, root
}

func mappedPosition(uri string, line uint32) protocol.DefinitionParams {
	col := uint32(1)
	if line == 0 {
		col = 9
	}
	return protocol.DefinitionParams{TextDocumentPositionParams: protocol.TextDocumentPositionParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: line, Character: col},
	}}
}

func TestMappedLoadNavigation(t *testing.T) {
	s, root := mappedProject(t)
	check := func(file, cell string, line uint32) {
		t.Helper()
		caller := filepath.Join(root, file)
		target := filepath.Join(root, cell, "sub", "defs.bzl")
		if links := linkTargets(t, s, caller, mappedCaller); !slices.Equal(links, []string{target}) {
			t.Errorf("%s links = %v, want %s", file, links, target)
		}
		for row, start := range []protocol.Position{{}, {Line: line, Character: 4}} {
			result, err := lspCall(t, s, "textDocument/definition", mappedPosition(pathToURI(caller), uint32(row)))
			loc, ok := result.([]protocol.Location)
			if err != nil || !ok || len(loc) != 1 || loc[0].Uri != pathToURI(target) || loc[0].Range.Start != start {
				t.Errorf("%s row %d: got %+v, %v, want %s at %+v", file, row, result, err, target, start)
			}
		}
	}
	check("case/BUCK", "tools", 0)
	check("app/BUCK", "vendor", 1)
	check("case/rule.bzl", "tools", 0)
	target := pathToURI(filepath.Join(root, "vendor", "sub", "defs.bzl"))
	openDoc(s, target, "\n\ndef emit(): pass\n")
	check("app/query.bxl", "vendor", 2)
	params := protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: target}, Position: protocol.Position{Line: 2, Character: 5}, NewName: "other"}
	if _, err := lspCall(t, s, "textDocument/rename", params); err == nil || !strings.Contains(err.Error(), "import") {
		t.Errorf("expected rename refusal for a possible importer, got %v", err)
	}
}

func TestMappedLoadBoundaries(t *testing.T) {
	s, root := mappedProject(t)
	for _, tc := range []struct{ file, module string }{
		{"other/defs.bzl", "@lib//sub:defs.bzl"},
		{"case/test.star", "@lib//sub:defs.bzl"},
		{"case/BUCK", "@unknown//sub:defs.bzl"},
		{"case/BUCK", "@lib//sub:missing.bzl"},
	} {
		if got := linkTargets(t, s, filepath.Join(root, tc.file), strings.Replace(mappedCaller, "@lib//sub:defs.bzl", tc.module, 1)); len(got) != 0 {
			t.Errorf("%+v gave %v", tc, got)
		}
	}
	outside := t.TempDir()
	createTestFile(t, outside, "defs.bzl", "def emit(): pass\n")
	if err := os.Symlink(outside, filepath.Join(root, "tools", "escape")); err == nil {
		openDoc(s, pathToURI(filepath.Join(root, "tools", "escape", "defs.bzl")), "def emit(): pass\n")
		if got := linkTargets(t, s, filepath.Join(root, "case", "BUCK"), strings.Replace(mappedCaller, "sub:", "escape:", 1)); len(got) != 0 {
			t.Errorf("link escapes workspace: %v", got)
		}
	}
}

func TestMappedLoadConfigChange(t *testing.T) {
	for _, method := range []string{"textDocument/definition", "textDocument/documentLink"} {
		t.Run(method, func(t *testing.T) {
			s, root := mappedProject(t)
			caller := filepath.Join(root, "app", "BUCK")
			openDoc(s, pathToURI(caller), mappedCaller)
			var request any = mappedPosition(pathToURI(caller), 1)
			if method == "textDocument/documentLink" {
				request = protocol.DocumentLinkParams{TextDocument: protocol.TextDocumentIdentifier{Uri: pathToURI(caller)}}
			}
			params, err := json.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			req := &Request{ID: rawID(1), Method: method, Params: params}
			s.PrepareRequest(req)
			config := filepath.Join(root, "app", ".buckconfig")
			createTestFile(t, root, "app/.buckconfig", "[cell_aliases]\nlib = tools\n")
			if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": pathToURI(config), "type": 2}}}); err != nil {
				t.Fatal(err)
			}
			result, err := s.Handle(t.Context(), req)
			if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified || result != nil {
				t.Fatalf("stale request got %v, %v", result, err)
			}
			if got := linkTargets(t, s, caller, mappedCaller); !slices.Equal(got, []string{filepath.Join(root, "tools", "sub", "defs.bzl")}) {
				t.Fatalf("after change: %v", got)
			}
			createTestFile(t, root, "app/.buckconfig", "[cell_aliases]\nlib = unknown\n")
			if got := linkTargets(t, s, caller, mappedCaller); len(got) != 0 {
				t.Errorf("kept stale mapping: %v", got)
			}
		})
	}
}

type mappedProvider struct {
	builtins.Provider
	calls int
}

func (p *mappedProvider) MappedLoads(dialect, workspace, from string) func(string) string {
	p.calls++
	if dialect != "starlark" || from != filepath.Join(workspace, "use.star") {
		return nil
	}
	return func(module string) string {
		if module == "@demo//:file.star" {
			return filepath.Join(workspace, "file.star")
		}
		return filepath.Join(workspace, "..", "outside.star")
	}
}

func TestMappedLoadProvider(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "ws")
	writeFiles(t, parent, map[string]string{"ws/file.star": "", "outside.star": ""})
	p := &mappedProvider{Provider: NewDefaultProvider()}
	s := NewServerWithDialect(nil, classifier.NewDefaultClassifier(), p)
	s.initialized = true
	s.rootURI = pathToURI(root)
	s.moreFolderURIs = []string{pathToURI(parent)}
	caller := filepath.Join(root, "use.star")
	const content = "load(\"@demo//:file.star\",\"x\")\nload(\"@other//:file.star\",\"y\")\n"
	if got := linkTargets(t, s, caller, content); !slices.Equal(got, []string{filepath.Join(root, "file.star")}) || p.calls != 1 {
		t.Fatalf("links %v, provider called %d times", got, p.calls)
	}
	// An ambiguous document must not fall back to disk.
	uri := pathToURI(filepath.Join(root, "file.star"))
	openDoc(s, uri, "")
	openDoc(s, strings.Replace(uri, "file://", "file://localhost", 1), "")
	if got := linkTargets(t, s, caller, content); len(got) != 0 {
		t.Errorf("ambiguous links: %v", got)
	}
}

func TestMappedCellIdentity(t *testing.T) {
	s, root := mappedProject(t)
	caller := filepath.Join(root, "case", "BUCK")
	set := func(extra string) {
		t.Helper()
		createTestFile(t, root, ".buckconfig", "[cells]\nrepo = .\ntools = tools\n"+extra)
	}
	target := filepath.Join(root, "tools", "sub", "defs.bzl")
	set("lib = tools\nprelude = prelude\n[external_cells]\nprelude = bundled\n")
	if got := linkTargets(t, s, caller, mappedCaller); !slices.Equal(got, []string{target}) {
		t.Errorf("two names for one local cell alongside bundled prelude: %v", got)
	}
	set("lib = tools\n[external_cells]\ntools = git\n")
	if got := linkTargets(t, s, caller, mappedCaller); len(got) != 0 {
		t.Errorf("second name exposed an external cell: %v", got)
	}
	set("[cell_aliases]\nlib = tools\n[external_cells]\ntools = git\n")
	if got := linkTargets(t, s, caller, mappedCaller); len(got) != 0 {
		t.Errorf("exposed local decoy for a fetched cell: %v", got)
	}
	set("[cell_aliases]\nlib = tools\n")
	createTestFile(t, root, ".buckconfig.local", "[cell_aliases]\nlib = repo\n")
	if got := linkTargets(t, s, caller, mappedCaller); len(got) != 0 {
		t.Errorf("ignored local overrides: %v", got)
	}
}
