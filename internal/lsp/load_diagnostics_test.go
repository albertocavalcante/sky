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

func TestDiagnosticsCheckBuiltinCalls(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	createTestFile(t, dir, "MODULE.bazel", "module(name = \"demo\")\n")
	const src = "def f():\n    fail(msg = \"x\")\n\nx = attr.string(zz = 1)\n"
	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)
	diags := s.computeDiagnostics(context.Background(), pathToURI(filepath.Join(dir, "main.bzl")), src)
	for code, tags := range map[string][]protocol.DiagnosticTag{
		"call-arguments":      nil,
		"deprecated-argument": {protocol.DiagnosticTagDeprecated},
	} {
		if !slices.ContainsFunc(diags, func(d protocol.Diagnostic) bool {
			return diagnosticCodeString(d.Code) == code && slices.Equal(d.Tags, tags)
		}) {
			t.Errorf("no %s diagnostic with tags %v: %+v", code, tags, diags)
		}
	}
}
