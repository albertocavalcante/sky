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

// buildtools before 10.3.0 could not read any of these files. Types are an
// extension, so plain Starlark still refuses them.
func TestNewTypeSyntax(t *testing.T) {
	const f = "def f(n: int) -> str:\n    \"\"\"Doc of f.\"\"\"\n    return n\n"
	for _, src := range []string{
		"type A = int\n",
		"type P[T] = tuple[T, T]\n",
		"W: list[str]\n",
		"def g[T](x: T) -> T:\n    return x\n",
		"def g(cb: Callable[..., None]):\n    return cb\n",
	} {
		s := newBundledServer()
		if got := hoverAt(t, s, "file:///ws/a.bzl", src+"len\n", strings.Count(src, "\n"), 1); !strings.Contains(got, "len") {
			t.Errorf("no hover after %q", src)
		}
		if got := hoverAt(t, s, "file:///ws/a.bzl", src+f, strings.Count(src, "\n"), 4); !strings.Contains(got, "def f(n: int) -> str") || !strings.Contains(got, "Doc of f.") {
			t.Errorf("hover of f after %q: %q", src, got)
		}
		const refusal = "type annotations are not allowed in the starlark dialect"
		openDoc(s, "file:///ws/a.star", src)
		if !slices.ContainsFunc(s.computeDiagnostics(t.Context(), "file:///ws/a.star", src), func(d protocol.Diagnostic) bool {
			return strings.Contains(d.Message, refusal)
		}) {
			t.Errorf("a.star: no error %q for %q", refusal, src)
		}
	}
}

func TestHoverOfNewTypeSyntax(t *testing.T) {
	for _, tc := range []struct {
		src, want string
		char      int
	}{
		{"def f[T](x: T) -> T:\n    return x\n", "def f[T](x: T) -> T", 4},
		{"def f(cb: Callable[..., None]):\n    return cb\n", "Callable[..., None]", 4},
		{"W: list[str]\nW = []\n", "W", 0},
	} {
		if got := hoverAt(t, newBundledServer(), "file:///ws/a.bzl", tc.src, 0, tc.char); !strings.Contains(got, tc.want) {
			t.Errorf("hover in %q: %q, want %q", tc.src, got, tc.want)
		}
	}
}
