package lsp

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestDiagnosticsReportLoadOfNonBzlFile(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	createTestFile(t, dir, "MODULE.bazel", "module(name = \"demo\")\n")
	const src = "load(\":data.txt\", \"x\")\nx()\n"
	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)
	diags := s.computeDiagnostics(context.Background(), pathToURI(filepath.Join(dir, "main.bzl")), src)
	if !slices.ContainsFunc(diags, func(d protocol.Diagnostic) bool {
		return d.Source == "skycheck" && diagnosticCodeString(d.Code) == "load-not-bzl"
	}) {
		t.Fatalf("no load-not-bzl diagnostic: %+v", diags)
	}
}
