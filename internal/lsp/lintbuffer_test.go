package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

func (s *Server) lintBuffer(path, content string) ([]linter.Finding, error) {
	return s.lintBufferContext(context.Background(), path, content)
}

// Linting uses the in-memory buffer: findings and replacement offsets must
// describe the buffer even when the file on disk is different (here the disk
// content has no findings at all, and a different length).
func TestLintBuffer_LintsGivenContent(t *testing.T) {
	s := newBazelLintServer()
	path := filepath.Join(t.TempDir(), "lib.bzl")
	if err := os.WriteFile(path, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	buf := "# header comment line\nload(\"//a:b.bzl\", \"unused\")\n\ndef f(a):\n    return a\n"
	findings, err := s.lintBuffer(path, buf)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range findings {
		if f.Rule != "load" || f.Line != 2 {
			continue
		}
		found = true
		r := f.Replacement
		if r == nil || r.Start != 22 || r.End != 50 {
			t.Fatalf("replacement = %+v, want offsets 22..50 of the buffer", r)
		}
		// The fix deletes the load line and keeps the comment above it.
		if got, want := buf[:r.Start]+r.Content+buf[r.End:], "# header comment line\n\ndef f(a):\n    return a\n"; got != want {
			t.Errorf("fixed buffer = %q, want %q", got, want)
		}
	}
	if !found {
		t.Errorf("no unused-load finding for the buffer (disk has none): %+v", findings)
	}
}

func TestLintBuffer_MissingFileOnDisk(t *testing.T) {
	s := NewServer(nil)
	path := filepath.Join(t.TempDir(), "absent.bzl")
	findings, err := s.lintBuffer(path, "load(\"//a:b.bzl\", \"unused\")\n")
	if err != nil {
		t.Fatalf("in-memory lint should not need the file: %v", err)
	}
	if len(findings) == 0 {
		t.Error("expected findings for the buffer")
	}
}

func TestUnsupportedGenericLiteralPublishesDiagnostic(t *testing.T) {
	s := NewServer(nil)
	for _, tc := range []struct {
		src, want  string
		start, end uint32
	}{
		{"x = b\"PK\"\n", "bytes literal", 4, 9},
		{"x = 5.e10\n", "floating-point exponent", 4, 9},
		{"x = \"😀\"; y = b\"PK\"\n", "bytes literal", 14, 19},
	} {
		diags := s.computeDiagnostics(context.Background(), "file:///test.star", tc.src)
		found := false
		for _, d := range diags {
			if d.Code.Value != "unsupported-syntax" {
				continue
			}
			found = true
			if !strings.Contains(d.Message, tc.want) || d.Range.Start.Character != tc.start || d.Range.End.Character != tc.end {
				t.Fatalf("%q: diagnostic=%+v", tc.src, d)
			}
		}
		if !found {
			t.Fatalf("%q: missing diagnostic: %+v", tc.src, diags)
		}
	}
}

func TestLintContent_UsesGivenBytes(t *testing.T) {
	s := NewServer(nil)
	path := filepath.Join(t.TempDir(), "BUILD")
	if err := os.WriteFile(path, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Buffer differs from disk; lint must not fail or use disk bytes.
	if _, err := s.lintBuffer(path, "y = 2\n"); err != nil {
		t.Fatal(err)
	}
	// Missing file on disk is fine: the buffer is what is linted.
	if _, err := s.lintBuffer(filepath.Join(t.TempDir(), "nope.bzl"), "y = 2\n"); err != nil {
		t.Errorf("in-memory lint should not need the file: %v", err)
	}
}

func TestLintBufferUsesOpenContentAndWorkspace(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"MODULE.bazel": `module(name = "example")` + "\n",
		"BUILD.bazel":  "",
		"helper.bzl": `def old():
    """
    Deprecated:
        use new.
    """
    pass
`,
		"main.bzl": "x = 1\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cls := classifier.ClassifierFunc(func(string) (classifier.Classification, error) {
		return classifier.Classification{Dialect: "bazel", FileKind: filekind.KindBzl}, nil
	})
	s := NewServerWithDialect(nil, cls, nil)
	s.rootURI = pathToURI(root)

	findings, err := s.lintBuffer(filepath.Join(root, "main.bzl"), `load(":helper.bzl", "old")`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range findings {
		if f.Rule == "deprecated-function" {
			found = true
		}
	}
	if !found {
		t.Errorf("in-memory load not analyzed: %+v", findings)
	}
}
