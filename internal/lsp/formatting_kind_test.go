package lsp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

func lspFormat(t *testing.T, uri, content string) string {
	t.Helper()
	s := tabTestServer(t, uri, content)
	res, err := lspCall(t, s, "textDocument/formatting", protocol.DocumentFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	})
	if err != nil {
		t.Fatalf("formatting %s: %v", uri, err)
	}
	edits, ok := res.([]protocol.TextEdit)
	if !ok {
		t.Fatalf("formatting %s: result %T", uri, res)
	}
	switch len(edits) {
	case 0:
		return content // already formatted
	case 1:
		return edits[0].NewText
	}
	t.Fatalf("formatting %s: %d edits, want at most 1", uri, len(edits))
	return ""
}

// The language server formats exactly like `skyfmt FILE`: the kind comes from
// the file name through the same classifier, so a BUILD file is formatted as a
// BUILD file (call arguments exploded, deps sorted), not as plain Starlark.
func TestFormattingMatchesSkyfmtForEveryFileKind(t *testing.T) {
	const build = "cc_binary(name = \"a\", deps = [\"b\", \"a\"])\n"
	const bzl = "def   f( x,y ):\n  return x+y\n"
	const module = "module(name = \"m\")\nbazel_dep(name=\"b\", version=\"1\")\nbazel_dep(name=\"a\", version=\"1\")\n"
	const workspace = "workspace(name=\"w\")\nload(\"@a//:b.bzl\",\"c\")\n"
	cases := []struct {
		name    string
		content string
		kind    filekind.Kind
	}{
		{"BUILD", build, filekind.KindBUILD},
		{"BUILD.bazel", build, filekind.KindBUILD},
		{"zlib.BUILD", build, filekind.KindBUILD},
		{"zlib.BUILD.bazel", build, filekind.KindBUILD},
		{"BUILD.plz", build, filekind.KindBUILD},
		{"WORKSPACE", workspace, filekind.KindWORKSPACE},
		{"WORKSPACE.bazel", workspace, filekind.KindWORKSPACE},
		{"MODULE.bazel", module, filekind.KindMODULE},
		{"ext.MODULE.bazel", module, filekind.KindMODULE},
		{"BUCK", build, filekind.KindBUCK},
		{"defs.bzl", bzl, filekind.KindBzl},
		{"rules.bxl", bzl, filekind.KindBzlBuck},
		{"plain.star", bzl, filekind.KindStarlark},
		{"Tiltfile", bzl, filekind.KindStarlark},
		{"types.skyi", bzl, filekind.KindSkyI},
		{"notes.txt", bzl, filekind.KindUnknown},
	}
	dir := t.TempDir()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatter.DetectKind(c.name); got != c.kind {
				t.Fatalf("DetectKind(%q) = %q, want %q", c.name, got, c.kind)
			}
			path := filepath.Join(dir, c.name)
			if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			cli := formatter.FormatFile(path) // what skyfmt does for a file argument
			var want string
			if cli.Err != nil {
				// skyfmt fails on this input; the server returns no edits.
				want = c.content
			} else {
				want = string(cli.Formatted)
			}
			if got := lspFormat(t, pathToURI(path), c.content); got != want {
				t.Errorf("LSP formatting differs from skyfmt\n got: %q\nwant: %q", got, want)
			}
		})
	}
}

// The motivating case, with literal expectations: the kind must change the output.
func TestFormattingRejectsUncheckedOutput(t *testing.T) {
	const uri = "file:///tmp/does-not-exist-sky/BUILD"
	// go.starlark.net does not read {1}, so the operand of not is not checked.
	const source = "x = not {1}\ny=2\n"
	s := tabTestServer(t, uri, source)
	res, err := lspCall(t, s, "textDocument/formatting", protocol.DocumentFormattingParams{
		TextDocument: protocol.TextDocumentIdentifier{Uri: uri},
	})
	if !errors.Is(err, formatter.ErrInvalidFormattedOutput) || res != nil {
		t.Fatalf("formatting = %v, %v; want explicit rejection without edits", res, err)
	}
}

func TestFormattingBuildFileIsMultiLineWithSortedDeps(t *testing.T) {
	const want = "cc_binary(\n    name = \"a\",\n    deps = [\n        \"a\",\n        \"b\",\n    ],\n)\n"
	got := lspFormat(t, "file:///tmp/does-not-exist-sky/pkg/BUILD", "cc_binary(name = \"a\", deps = [\"b\", \"a\"])\n")
	if got != want {
		t.Errorf("BUILD formatting = %q, want %q", got, want)
	}
}

// In a file that is not Bazel's, a load runs where it stands.
func TestFormattingKeepsLoadsInPlace(t *testing.T) {
	const content = "repo(name = \"mine\")\n\nload(\"ext://foo\", \"foo\")\n\nfoo(b=1,a=2)\n"
	const want = "repo(name = \"mine\")\n\nload(\"ext://foo\", \"foo\")\n\nfoo(b = 1, a = 2)\n"
	for _, name := range []string{"Tiltfile", "copy.bara.sky", "main.star"} {
		if got := lspFormat(t, "file:///tmp/does-not-exist-sky/"+name, content); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

// Documents without a recognisable file name format like `skyfmt` on stdin:
// plain Starlark. That covers untitled buffers and non-file URIs whose last
// segment says nothing, and non-file URIs that do name a kind use it.
func TestFormattingNonFileURIs(t *testing.T) {
	const content = "cc_binary(name = \"a\", deps = [\"b\", \"a\"])\n"
	plain, err := formatter.Format([]byte(content), "<stdin>", filekind.KindStarlark)
	if err != nil {
		t.Fatal(err)
	}
	build, err := formatter.Format([]byte(content), "BUILD", filekind.KindBUILD)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) == string(build) {
		t.Fatal("test input does not distinguish BUILD from plain Starlark")
	}
	cases := []struct{ uri, want string }{
		{"untitled:Untitled-1", string(plain)},
		{"untitled:BUILD", string(build)},
		{"vscode-notebook-cell:/x/nb.ipynb#W0sZmlsZQ%3D%3D", string(plain)},
		{"vscode-vfs://github/o/r/pkg/BUILD", string(build)},
		{"vscode-vfs://github/o/r/pkg/BUILD?ref=main", string(build)},
		{"https://example.com/pkg/BUILD#L1", string(build)},
		{"file:///tmp/does-not-exist-sky/with%20space/BUILD.bazel", string(build)},
	}
	for _, c := range cases {
		t.Run(c.uri, func(t *testing.T) {
			if got := lspFormat(t, c.uri, content); got != c.want {
				t.Errorf("formatting %s = %q, want %q", c.uri, got, c.want)
			}
		})
	}
}
