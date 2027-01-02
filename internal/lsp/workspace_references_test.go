package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

// referenceProject has one exported function and the ways other files use it.
var referenceProject = map[string]string{
	"MODULE.bazel": "",
	"pkg/BUILD": `load(":defs.bzl", "image_ref")
genrule(name = "g", cmd = image_ref("x"))
`,
	"pkg/defs.bzl": `def image_ref(repo):
    return repo

def local_user():
    return image_ref("a")

def _private():
    return _private
`,
	"app/alias.bzl": `load("//pkg:defs.bzl", ref = "image_ref")
X = ref("b")
`,
	// A parameter with the name is another variable.
	"app/shadow.bzl": `load("//pkg:defs.bzl", "image_ref")
def f(image_ref):
    return image_ref
Y = image_ref
`,
	// The same name from another file is another function.
	"other/defs.bzl": "def image_ref():\n    return 1\n",
	"other/use.bzl": `load(":defs.bzl", "image_ref")
Z = image_ref()
`,
	"broken.bzl": "load(\"//pkg:defs.bzl\", \"image_ref\")\ndef (\n",
}

// The uses of image_ref in pkg/defs.bzl, without its declarations.
var imageRefUses = []string{
	"app/alias.bzl:1:31", "app/alias.bzl:2:5",
	"app/shadow.bzl:1:25", "app/shadow.bzl:4:5",
	"pkg/BUILD:1:20", "pkg/BUILD:2:27",
	"pkg/defs.bzl:5:12",
}

func referenceServer(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, referenceProject)
	return openFolders(t, pathToURI(root)), root
}

func openReferenceFile(t *testing.T, s *Server, root, name string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	openDoc(s, pathToURI(filepath.Join(root, name)), string(content))
}

func referenceParams(root, name string, line, char uint32, declaration bool) protocol.ReferenceParams {
	return protocol.ReferenceParams{
		TextDocumentPositionParams: protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{Uri: pathToURI(filepath.Join(root, name))},
			Position:     protocol.Position{Line: line, Character: char},
		},
		Context: protocol.ReferenceContext{IncludeDeclaration: declaration},
	}
}

// referencesAt returns file:line:column of each reference, counted from one.
func referencesAt(t *testing.T, s *Server, root, name string, line, char uint32, declaration bool) []string {
	t.Helper()
	locs, _ := callLSP(t, s, "textDocument/references", referenceParams(root, name, line, char, declaration)).([]protocol.Location)
	var got []string
	for _, loc := range locs {
		rel, err := filepath.Rel(root, uriToPath(loc.Uri))
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s:%d:%d", filepath.ToSlash(rel), loc.Range.Start.Line+1, loc.Range.Start.Character+1))
	}
	return got
}

func wantReferences(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("references:\n got %s\nwant %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}

func TestWorkspaceReferences(t *testing.T) {
	for _, tt := range []struct {
		name, file string
		line, char uint32
	}{
		{"from the definition", "pkg/defs.bzl", 0, 5},
		{"from a use in a build file", "pkg/BUILD", 1, 28},
		{"from a loaded name", "pkg/BUILD", 0, 21},
		{"from an alias", "app/alias.bzl", 1, 5},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, root := referenceServer(t)
			openReferenceFile(t, s, root, tt.file)
			wantReferences(t, referencesAt(t, s, root, tt.file, tt.line, tt.char, false), imageRefUses)
		})
	}
}

func TestWorkspaceReferencesIncludeDeclaration(t *testing.T) {
	s, root := referenceServer(t)
	openReferenceFile(t, s, root, "pkg/defs.bzl")
	// The alias declares a name too. An unaliased load is listed once.
	want := append([]string{"app/alias.bzl:1:24", "pkg/defs.bzl:1:5"}, imageRefUses...)
	slices.Sort(want)
	wantReferences(t, referencesAt(t, s, root, "pkg/defs.bzl", 0, 5, true), want)
}

// Names that no other file can load, or whose origin is unknown, stay local.
func TestWorkspaceReferencesStayLocal(t *testing.T) {
	s, root := referenceServer(t)
	writeFiles(t, root, map[string]string{
		"steal.bzl":   "load(\"//pkg:defs.bzl\", \"_private\")\n_private()\n",
		"missing.bzl": "load(\"//gone:defs.bzl\", \"image_ref\")\nimage_ref()\n",
		"absent.bzl":  "load(\"//pkg:defs.bzl\", \"absent\")\nabsent()\n",
	})
	for _, file := range []string{"pkg/defs.bzl", "app/shadow.bzl", "missing.bzl", "absent.bzl"} {
		openReferenceFile(t, s, root, file)
	}
	wantReferences(t, referencesAt(t, s, root, "pkg/defs.bzl", 6, 5, false), []string{"pkg/defs.bzl:8:12"})
	wantReferences(t, referencesAt(t, s, root, "app/shadow.bzl", 2, 12, false), []string{"app/shadow.bzl:3:12"})
	wantReferences(t, referencesAt(t, s, root, "missing.bzl", 1, 1, false), []string{"missing.bzl:2:1"})
	wantReferences(t, referencesAt(t, s, root, "absent.bzl", 1, 1, false), []string{"absent.bzl:2:1"})
}

// Many clients report no file changes, so the answer must not depend on them.
func TestWorkspaceReferencesSeeCurrentFiles(t *testing.T) {
	s, root := referenceServer(t)
	openReferenceFile(t, s, root, "pkg/defs.bzl")
	writeFiles(t, root, map[string]string{"zz.bzl": "load(\"//pkg:defs.bzl\", \"image_ref\")\n\nimage_ref(1)\n"})
	if err := os.Remove(filepath.Join(root, "pkg", "BUILD")); err != nil {
		t.Fatal(err)
	}
	// An unsaved buffer wins over the file on disk.
	openDoc(s, pathToURI(filepath.Join(root, "app/alias.bzl")), "X = 1\n")
	wantReferences(t, referencesAt(t, s, root, "pkg/defs.bzl", 0, 5, false), []string{
		"app/shadow.bzl:1:25", "app/shadow.bzl:4:5", "pkg/defs.bzl:5:12", "zz.bzl:1:25", "zz.bzl:3:1",
	})
}

// A request can arrive before the startup scan has listed any file.
func TestWorkspaceReferencesBeforeScan(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, referenceProject)
	s := NewServer(nil)
	callLSP(t, s, "initialize", map[string]any{"capabilities": map[string]any{}, "rootUri": pathToURI(root)})
	s.initialized = true
	openReferenceFile(t, s, root, "pkg/defs.bzl")
	wantReferences(t, referencesAt(t, s, root, "pkg/defs.bzl", 0, 5, false), imageRefUses)
}

// A part of the answer would look like all of it.
func TestWorkspaceReferencesCancelled(t *testing.T) {
	s, root := referenceServer(t)
	openReferenceFile(t, s, root, "pkg/defs.bzl")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	params, err := json.Marshal(referenceParams(root, "pkg/defs.bzl", 0, 5, false))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Handle(ctx, &Request{Method: "textDocument/references", ID: rawID(1), Params: params})
	var response *ResponseError
	if !errors.As(err, &response) || response.Code != CodeRequestCancelled {
		t.Errorf("cancelled references = %v, %v, want code %d", got, err, CodeRequestCancelled)
	}
}

func TestWorkspaceReferencesSkipLinksOutside(t *testing.T) {
	s, root := referenceServer(t)
	outside := filepath.Join(t.TempDir(), "out.bzl")
	if err := os.WriteFile(outside, []byte("load(\"//pkg:defs.bzl\", \"image_ref\")\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.bzl")); err != nil {
		t.Skip(err)
	}
	openReferenceFile(t, s, root, "pkg/defs.bzl")
	wantReferences(t, referencesAt(t, s, root, "pkg/defs.bzl", 0, 5, false), imageRefUses)
}
