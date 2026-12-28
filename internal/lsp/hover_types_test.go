package lsp

import (
	"path/filepath"
	"testing"
)

// Type annotations are an extension, not in the Starlark spec, so hover reads
// them only in a file whose dialect has them.
func TestHoverInTypedFiles(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	const typed = "def greet(name: str, *, n: int=1) -> list[str]:\n" +
		"    \"\"\"Return a greeting.\n\n    Args:\n      name: who\n    \"\"\"\n    return [name] * n\n\n" +
		"LIMIT: int = 3\ngreet(\"Ada\", n=LIMIT)\n"
	const (
		call  = 9
		greet = "```starlark\ndef greet(name: str, *, n: int = 1) -> list[str]\n```\n\nReturn a greeting.\n\n**Args:**\n- `name`: who\n"
		limit = "```starlark\nLIMIT: int = 3\n```\n"
	)
	for _, tt := range []struct {
		name, marker, file string
		typed              bool
	}{
		{"Buck2 .bzl", ".buckconfig", "defs.bzl", true},
		{"Buck2 .bxl", ".buckconfig", "query.bxl", true},
		{"Buck2 BUCK", ".buckconfig", "BUCK", false},
		{"Bazel .bzl", "MODULE.bazel", "defs.bzl", true},
		{"Bazel BUILD", "MODULE.bazel", "BUILD.bazel", false},
		{"plain Starlark", "", "a.star", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			if tt.marker != "" {
				createTestFile(t, base, tt.marker, "")
			}
			s, _ := projectServer(t)
			uri := pathToURI(filepath.Join(base, tt.file))
			wantGreet, wantLimit := "", ""
			if tt.typed {
				wantGreet, wantLimit = greet, limit
			}
			if got := hoverAt(t, s, uri, typed, call, 1); got != wantGreet {
				t.Errorf("greet: %q, want %q", got, wantGreet)
			}
			if got := hoverAt(t, s, uri, typed, call, 16); got != wantLimit {
				t.Errorf("LIMIT: %q, want %q", got, wantLimit)
			}
			// Without types, hover works as before in all of them.
			const plain = "def greet(name, n=1):\n    \"\"\"Return a greeting.\"\"\"\n\ngreet(\"Ada\")\n"
			want := "```starlark\ndef greet(name, n=1)\n```\n\nReturn a greeting.\n"
			if got := hoverAt(t, s, uri, plain, 3, 1); got != want {
				t.Errorf("without types: %q, want %q", got, want)
			}
		})
	}
}
