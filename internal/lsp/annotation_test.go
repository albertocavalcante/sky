package lsp

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestDiagnosticsOfAnnotatedFiles(t *testing.T) {
	const src = "\"\"\"doc\"\"\"\n\nload(\":t.bzl\", \"T\")\n\ndef _f(x: list[T], *, y: strr) -> T | None:\n    z: dict[str, T] = {y: x}\n    return z\n\nVALUE = _f\n"
	for path, want := range map[string][]string{
		"/ws/a.bxl":  {"undefined: strr (did you mean str?)"},
		"/ws/a.bzl":  nil,
		"/ws/a.scl":  {"type annotations are not allowed in .scl files of the bazel dialect"},
		"/ws/a.star": {"type annotations are not allowed in the starlark dialect"},
	} {
		s := newBundledServer()
		openDoc(s, "file://"+path, src)
		var got []string
		for _, d := range s.computeDiagnostics(context.Background(), "file://"+path, src) {
			if !strings.Contains(d.Message, "docstring") {
				got = append(got, d.Message)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

// No action may remove a load that only a type uses.
func TestCodeActionKeepsLoadOfType(t *testing.T) {
	s := newBundledServer()
	const uri = "file:///ws/a.bzl"
	openDoc(s, uri, "load(\":t.bzl\", \"T\")\n\ndef f(x: T | None):\n    return x\n")
	for _, action := range requestCodeActions(t, s, uri, protocol.Range{End: protocol.Position{Line: 4}}) {
		t.Errorf("unexpected action: %s", action.Title)
	}
}

// The indentation behind an annotation is still checked.
func TestTabIndentationBehindAnnotation(t *testing.T) {
	const head = "def f(x: list[int]) -> a.b:\n\tif x:\n\t\treturn x\n"
	if got := analyzeIndentation([]byte(head + "\treturn 1\n")); got.Rejected || !got.HasTabs {
		t.Errorf("valid file: %+v", got)
	}
	if got := analyzeIndentation([]byte(head + "\t return 1\n")); !got.Rejected {
		t.Errorf("a dedent between two levels must be rejected: %+v", got)
	}
}
