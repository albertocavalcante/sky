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

func TestDiagnosticsReportTypeErrors(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)
	uri := pathToURI(filepath.Join(t.TempDir(), "main.star"))
	const bad = "cups = [1]\ntotal = \"é😀\" + cups[0]"
	for src, want := range map[string]int{
		bad:                               1,
		"\ufeff" + bad:                    1,
		bad + "\nbroken = [":              0,
		"def f():\n  return 1\n\nf() + 1": 0, // the types of results are not known yet
	} {
		var found []protocol.Diagnostic
		for _, d := range s.computeDiagnostics(t.Context(), uri, src) {
			if diagnosticCodeString(d.Code) == "type-error" {
				found = append(found, d)
			}
		}
		if len(found) != want {
			t.Errorf("%q: %+v, want %d", src, found, want)
		}
		// Editors count the emoji as two.
		span := protocol.Range{Start: protocol.Position{Line: 1, Character: 8}, End: protocol.Position{Line: 1, Character: 23}}
		if want == 1 && len(found) == 1 && (found[0].Range != span || found[0].Severity != protocol.DiagnosticSeverityWarning || found[0].Source != "skycheck") {
			t.Errorf("%q: %+v, want a skycheck warning at %v", src, found[0], span)
		}
	}
}
