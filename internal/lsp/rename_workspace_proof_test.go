package lsp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestRenamePublicMacroWorkspaceProof(t *testing.T) {
	for _, tc := range []struct {
		name, source, other string
		openOther, want     bool
	}{
		{"no importer", "def macro(name):\n    return name\nmacro(name = \"ok\")\n", "x = 1\n", false, true},
		{"on disk importer", "def macro(name):\n    return name\n", "load(\":defs.bzl\", alias = \"macro\")\n", false, false},
		{"unsaved importer", "def macro(name):\n    return name\n", "load(\":defs.bzl\", alias = \"macro\")\n", true, false},
		{"unresolved load", "def macro(name):\n    return name\n", "load(\"@repo//:x.bzl\", \"macro\")\n", false, false},
		{"escaped macro", "def macro(name):\n    return name\nalias = macro\n", "x = 1\n", false, false},
		{"unparseable file", "def macro(name):\n    return name\n", "def (\n", false, false},
		{"missing load", "def macro(name):\n    return name\n", "load(\":missing.bzl\", \"unrelated\")\n", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			defs := filepath.Join(root, "defs.bzl")
			other := filepath.Join(root, "other.bzl")
			if err := os.WriteFile(defs, []byte(tc.source), 0644); err != nil {
				t.Fatal(err)
			}
			content := tc.other
			if tc.openOther {
				content = "x = 1\n"
			}
			if err := os.WriteFile(other, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
			s := NewServer(nil)
			s.rootURI = pathToURI(root)
			uri := pathToURI(defs)
			openDoc(s, uri, tc.source)
			if tc.openOther {
				openDoc(s, pathToURI(other), tc.other)
			}
			p, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: 0, Character: 11}, NewName: "label"})
			result, err := s.handleRename(context.Background(), p)
			if (err == nil && result != nil) != tc.want {
				t.Fatalf("rename = %v, %v; success want %v", result, err, tc.want)
			}
		})
	}
}

func TestRenameWorkspaceProofRejectsAmbiguity(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink", "unknown extension importer", "cancelled"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "defs.bzl")
			source := "def macro(name):\n    return name\n"
			if err := os.WriteFile(path, []byte(source), 0644); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "symlink":
				if err := os.Symlink(path, filepath.Join(root, "link")); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			case "hardlink":
				if err := os.Link(path, filepath.Join(root, "alias.bzl")); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
			case "unknown extension importer":
				if err := os.WriteFile(filepath.Join(root, "script.txt"), []byte("load(\":defs.bzl\", \"macro\")\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			s := NewServer(nil)
			s.rootURI = pathToURI(root)
			uri := pathToURI(path)
			openDoc(s, uri, source)
			p, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: 0, Character: 11}, NewName: "label"})
			ctx := context.Background()
			if kind == "cancelled" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			if result, err := s.handleRename(ctx, p); err == nil && result != nil {
				t.Fatalf("unsafe rename accepted: %v", result)
			}
		})
	}
}

func TestRenameWorkspaceProofCaseVariantImporter(t *testing.T) {
	root := t.TempDir()
	source := "def macro(name):\n    return name\n"
	actual := filepath.Join(root, "Defs.bzl")
	if err := os.WriteFile(actual, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "defs.bzl")
	if _, err := os.Stat(alias); err != nil {
		t.Skip("filesystem is case-sensitive")
	}
	if err := os.WriteFile(filepath.Join(root, "use.bzl"), []byte("load(\":Defs.bzl\", \"macro\")\n"), 0644); err != nil {
		t.Fatal(err)
	}
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	uri := pathToURI(alias)
	openDoc(s, uri, source)
	params, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: 0, Character: 11}, NewName: "label"})
	if result, err := s.handleRename(context.Background(), params); err == nil && result != nil {
		t.Fatalf("case-variant importer was ignored: %v", result)
	}
}

func TestRenameWorkspaceProofGitMetadataBoundary(t *testing.T) {
	root := t.TempDir()
	// Git hooks export GIT_DIR. With it, git init would reinitialize the
	// repository being committed to, and mark it bare, instead of root.
	gitInit := exec.Command("git", "init", "--quiet", root)
	gitInit.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	if out, err := gitInit.CombinedOutput(); err != nil {
		t.Skipf("git init unavailable: %v: %s", err, out)
	}
	// An ordinary repository may contain objects too large to scan as source.
	if err := os.WriteFile(filepath.Join(root, ".git", "large-object"), make([]byte, (2<<20)+1), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "defs.bzl")
	source := "def macro(name):\n    return name\n"
	if err := os.WriteFile(path, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	s := NewServer(nil)
	s.rootURI = pathToURI(root)
	uri := pathToURI(path)
	openDoc(s, uri, source)
	params, _ := json.Marshal(protocol.RenameParams{TextDocument: protocol.TextDocumentIdentifier{Uri: uri}, Position: protocol.Position{Line: 0, Character: 11}, NewName: "label"})
	if result, err := s.handleRename(context.Background(), params); err != nil || result == nil {
		t.Fatalf("rename in Git checkout: %v, %v", result, err)
	}
	if err := os.WriteFile(filepath.Join(root, "use.bzl"), []byte("load(\"//.git:defs.bzl\", \"macro\")\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if result, err := s.handleRename(context.Background(), params); err == nil && result != nil {
		t.Fatalf("load into excluded metadata accepted: %v", result)
	}
}
