package lsp

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestBazelPreludeNamesFollowEdits(t *testing.T) {
	const (
		prelude = "tools/build_rules/prelude_bazel"
		build   = "print(FOO, BAR)\n"
	)
	f := newRecheckFixture(t, map[string]string{
		"MODULE.bazel": "", "tools/build_rules/BUILD": "", prelude: "FOO = 1\n", "a/BUILD": build,
	})
	undefined := func() string {
		t.Helper()
		diagnostics, ok := latestPublishedDiagnostics(t, f.out, f.uri("a/BUILD"))
		if !ok {
			t.Fatal("no diagnostics published")
		}
		var names []string
		for _, d := range findDiagnosticsByCode(diagnostics, "undefined") {
			names = append(names, textOf(build, d.Range))
		}
		return strings.Join(names, " ")
	}

	f.open("a/BUILD", build)
	if got := undefined(); got != "BAR" {
		t.Errorf("with the prelude on disk: undefined = %q, want BAR", got)
	}
	f.open(prelude, "FOO = 1\n")
	f.change(prelude, "BAR = 1\n")
	if got := undefined(); got != "FOO" {
		t.Errorf("after an unsaved edit: undefined = %q, want FOO", got)
	}
	f.send("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": f.uri(prelude)}})
	if got := undefined(); got != "BAR" {
		t.Errorf("after closing without saving: undefined = %q, want BAR", got)
	}
	createTestFile(t, f.base, prelude, "FOO = 1\nBAR = 1\n")
	f.send("workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": f.uri(prelude), "type": 2}}})
	if got := undefined(); got != "" {
		t.Errorf("after a change on disk: undefined = %q, want none", got)
	}
}

// textOf returns the ASCII text in a range of one line.
func textOf(content string, r protocol.Range) string {
	return strings.Split(content, "\n")[r.Start.Line][r.Start.Character:r.End.Character]
}
