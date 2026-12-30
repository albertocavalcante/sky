package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
)

func hasDiagnosticCode(diags []protocol.Diagnostic, code string) bool {
	return slices.ContainsFunc(diags, func(d protocol.Diagnostic) bool {
		return diagnosticCodeString(d.Code) == code
	})
}

func findDiagnosticsByCode(diags []protocol.Diagnostic, code string) []protocol.Diagnostic {
	var out []protocol.Diagnostic
	for _, d := range diags {
		if diagnosticCodeString(d.Code) == code {
			out = append(out, d)
		}
	}
	return out
}

func latestPublishedDiagnostics(t *testing.T, out *syncBuffer, uri string) ([]protocol.Diagnostic, bool) {
	t.Helper()
	var latest []protocol.Diagnostic
	found := false
	for _, m := range decodeResponses(t, out.String()) {
		if string(m["method"]) != `"textDocument/publishDiagnostics"` {
			continue
		}
		var params protocol.PublishDiagnosticsParams
		if err := json.Unmarshal(m["params"], &params); err != nil {
			t.Fatal(err)
		}
		if params.Uri == uri {
			latest = params.Diagnostics
			found = true
		}
	}
	return latest, found
}

func waitDiagnosticJobIfPresent(t *testing.T, s *Server, uri string) {
	t.Helper()
	s.mu.RLock()
	job := s.diagnosticJobs[uri]
	s.mu.RUnlock()
	if job != nil {
		waitDiagnosticTest(t, job.done)
	}
}

func TestWorkspaceCheck_LiveOpenBufferEdit(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()

	const buildSrc = "load(\":lib.bzl\", \"FOO\")\nprint(FOO)\n"
	const libWithFoo = "FOO = 1\n"
	const libWithoutFoo = "BAR = 2\n"

	createTestFile(t, base, "MODULE.bazel", "module(name = \"demo\")\n")
	createTestFile(t, base, "BUILD.bazel", buildSrc)
	createTestFile(t, base, "lib.bzl", libWithFoo)

	buildURI := pathToURI(filepath.Join(base, "BUILD.bazel"))
	libURI := pathToURI(filepath.Join(base, "lib.bzl"))

	s, out := projectServer(t)
	t.Cleanup(s.StopBackground)

	// Open BUILD.bazel and lib.bzl with FOO present.
	if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": buildURI, "version": 1, "languageId": "starlark", "text": buildSrc},
	}); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticJobIfPresent(t, s, buildURI)

	if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": libURI, "version": 1, "languageId": "starlark", "text": libWithFoo},
	}); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticJobIfPresent(t, s, libURI)
	waitDiagnosticJobIfPresent(t, s, buildURI)

	initial, ok := latestPublishedDiagnostics(t, out, buildURI)
	if !ok {
		t.Fatalf("expected published diagnostics for %s", buildURI)
	}
	if hasDiagnosticCode(initial, workspacecheck.CodeLoadMissingSymbol) {
		t.Fatalf("unexpected load-missing-symbol when FOO exists: %+v", initial)
	}

	// Edit lib.bzl in memory (unsaved!) to remove FOO; disk still has FOO = 1.
	sendDidChange(t, s, libURI, 2, `[{"text":"BAR = 2\n"}]`)
	waitDiagnosticJobIfPresent(t, s, libURI)
	waitDiagnosticJobIfPresent(t, s, buildURI)

	published, ok := latestPublishedDiagnostics(t, out, buildURI)
	if !ok {
		t.Fatalf("expected updated diagnostics for %s after unsaved edit", buildURI)
	}
	missing := findDiagnosticsByCode(published, workspacecheck.CodeLoadMissingSymbol)
	if len(missing) != 1 {
		t.Fatalf("after removing FOO in memory: expected 1 %s, got %+v", workspacecheck.CodeLoadMissingSymbol, published)
	}
	if missing[0].Source != "skycheck" {
		t.Errorf("source = %q, want %q", missing[0].Source, "skycheck")
	}
	if missing[0].Severity != protocol.DiagnosticSeverityError {
		t.Errorf("severity = %v, want error", missing[0].Severity)
	}

	// Direct computeDiagnostics also reflects the live unsaved buffer.
	direct := s.computeDiagnostics(t.Context(), buildURI, buildSrc)
	if !hasDiagnosticCode(direct, workspacecheck.CodeLoadMissingSymbol) {
		t.Fatalf("computeDiagnostics did not report %s for unsaved edit: %+v", workspacecheck.CodeLoadMissingSymbol, direct)
	}

	// Restore FOO = 1 in memory (still unsaved!) and verify diagnostic clears.
	sendDidChange(t, s, libURI, 3, `[{"text":"FOO = 1\n"}]`)
	waitDiagnosticJobIfPresent(t, s, libURI)
	waitDiagnosticJobIfPresent(t, s, buildURI)

	restored, ok := latestPublishedDiagnostics(t, out, buildURI)
	if !ok {
		t.Fatalf("expected updated diagnostics for %s after restoring FOO", buildURI)
	}
	if hasDiagnosticCode(restored, workspacecheck.CodeLoadMissingSymbol) {
		t.Fatalf("expected %s to clear after restoring FOO in memory, got %+v", workspacecheck.CodeLoadMissingSymbol, restored)
	}

	// Remove FOO again, then close lib.bzl without saving: fallback to disk restores FOO = 1.
	sendDidChange(t, s, libURI, 4, `[{"text":"BAR = 2\n"}]`)
	waitDiagnosticJobIfPresent(t, s, buildURI)
	if !hasDiagnosticCode(s.computeDiagnostics(t.Context(), buildURI, buildSrc), workspacecheck.CodeLoadMissingSymbol) {
		t.Fatal("expected load-missing-symbol before didClose")
	}
	if _, err := lspCall(t, s, "textDocument/didClose", map[string]any{
		"textDocument": map[string]any{"uri": libURI},
	}); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticJobIfPresent(t, s, buildURI)
	afterClose, _ := latestPublishedDiagnostics(t, out, buildURI)
	if hasDiagnosticCode(afterClose, workspacecheck.CodeLoadMissingSymbol) {
		t.Fatalf("expected %s to clear after closing unsaved buffer (disk still has FOO): %+v", workspacecheck.CodeLoadMissingSymbol, afterClose)
	}

	// Unsaved new file (not yet written to disk) satisfies FileExists + ReadFile.
	const newSrc = "load(\":unsaved.bzl\", \"NEW_SYM\")\nprint(NEW_SYM)\n"
	unsavedURI := pathToURI(filepath.Join(base, "unsaved.bzl"))
	if !hasDiagnosticCode(s.computeDiagnostics(t.Context(), buildURI, newSrc), workspacecheck.CodeLoadUnresolvedTarget) {
		t.Fatal("expected load-unresolved-target before opening unsaved.bzl")
	}
	if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": unsavedURI, "version": 1, "languageId": "starlark", "text": "NEW_SYM = 42\n"},
	}); err != nil {
		t.Fatal(err)
	}
	afterOpenNew := s.computeDiagnostics(t.Context(), buildURI, newSrc)
	if hasDiagnosticCode(afterOpenNew, workspacecheck.CodeLoadUnresolvedTarget) || hasDiagnosticCode(afterOpenNew, workspacecheck.CodeLoadMissingSymbol) {
		t.Fatalf("expected unsaved in-memory file to resolve cleanly, got %+v", afterOpenNew)
	}
}

func TestWorkspaceCheck_AllBazelRulesAndDeduplication(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()

	files := map[string]string{
		"MODULE.bazel": strings.Join([]string{
			`module(name = "demo")`,
			`bazel_dep(name = "rules_foo", version = "1.0.0", repo_name = "my_foo")`,
			`bazel_dep(name = "dev_tool", version = "1.0.0", dev_dependency = True)`,
		}, "\n") + "\n",
		"BUILD.bazel": "",
		"defs.bzl":    "GOOD = 1\n_PRIV = 2\n",
		"priv.bzl":    "visibility(\"private\")\nSECRET = 1\n",
		"cyc_a.bzl":   "load(\":cyc_b.bzl\", \"B\")\nA = B\n",
		"cyc_b.bzl":   "load(\":cyc_a.bzl\", \"A\")\nB = A\n",
		"pkg/BUILD.bazel": strings.Join([]string{
			`load("//:defs.bzl", "_PRIV", "GOOOD")`,
			`load("//:missing.bzl", "M")`,
			`load("//:priv.bzl", "SECRET")`,
			`load("@rules_foo//:foo.bzl", "F")`,
			`load("@dev_tool//:tool.bzl", "T")`,
			`print(_PRIV, GOOOD, M, SECRET, F, T)`,
		}, "\n") + "\n",
		"pkg/rules.bzl": strings.Join([]string{
			`load("@dev_tool//:tool.bzl", "T")`,
			`VAL = T`,
		}, "\n") + "\n",
	}
	for rel, content := range files {
		createTestFile(t, base, rel, content)
	}

	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)

	pkgBuildPath := filepath.Join(base, "pkg", "BUILD.bazel")
	pkgDiags := s.computeDiagnostics(t.Context(), pathToURI(pkgBuildPath), files["pkg/BUILD.bazel"])

	wantPkgCodes := map[string]protocol.DiagnosticSeverity{
		workspacecheck.CodeLoadPrivateSymbol:          protocol.DiagnosticSeverityError,
		workspacecheck.CodeLoadUnresolvedTarget:       protocol.DiagnosticSeverityError,
		workspacecheck.CodeLoadMissingSymbol:          protocol.DiagnosticSeverityError,
		workspacecheck.CodeBzlLoadVisibilityViolation: protocol.DiagnosticSeverityError,
		workspacecheck.CodeBzlmodRepoNameMismatch:     protocol.DiagnosticSeverityError,
	}
	for code, wantSev := range wantPkgCodes {
		matched := findDiagnosticsByCode(pkgDiags, code)
		if len(matched) != 1 {
			t.Errorf("expected 1 %q diagnostic in pkg/BUILD.bazel, got %d (all: %+v)", code, len(matched), pkgDiags)
			continue
		}
		if matched[0].Source != "skycheck" {
			t.Errorf("%q source = %q, want skycheck", code, matched[0].Source)
		}
		if matched[0].Severity != wantSev {
			t.Errorf("%q severity = %v, want %v", code, matched[0].Severity, wantSev)
		}
	}
	if hasDiagnosticCode(pkgDiags, workspacecheck.CodeBzlmodDevDepLeak) {
		t.Errorf("BUILD.bazel should not report %s, got %+v", workspacecheck.CodeBzlmodDevDepLeak, pkgDiags)
	}

	// bzlmod-dev-dep-leak applies to .bzl/.scl files in named modules.
	rulesPath := filepath.Join(base, "pkg", "rules.bzl")
	rulesDiags := s.computeDiagnostics(t.Context(), pathToURI(rulesPath), files["pkg/rules.bzl"])
	devLeaks := findDiagnosticsByCode(rulesDiags, workspacecheck.CodeBzlmodDevDepLeak)
	if len(devLeaks) != 1 {
		t.Fatalf("expected 1 %s in pkg/rules.bzl, got %+v", workspacecheck.CodeBzlmodDevDepLeak, rulesDiags)
	}
	if devLeaks[0].Source != "skycheck" || devLeaks[0].Severity != protocol.DiagnosticSeverityWarning {
		t.Errorf("unexpected dev-dep-leak diagnostic metadata: %+v", devLeaks[0])
	}

	// Private load symbol must NOT produce a duplicate resolve-error from single-file skycheck.
	for _, d := range pkgDiags {
		if diagnosticCodeString(d.Code) == "resolve-error" && strings.Contains(d.Message, "leading underscores") {
			t.Errorf("unexpected duplicate resolve-error alongside load-private-symbol: %+v", d)
		}
	}

	// Cycle detection in cyc_a.bzl.
	cycPath := filepath.Join(base, "cyc_a.bzl")
	cycDiags := s.computeDiagnostics(t.Context(), pathToURI(cycPath), files["cyc_a.bzl"])
	cycles := findDiagnosticsByCode(cycDiags, workspacecheck.CodeLoadCycle)
	if len(cycles) != 1 {
		t.Fatalf("expected 1 %s in cyc_a.bzl, got %+v", workspacecheck.CodeLoadCycle, cycDiags)
	}
	if cycles[0].Source != "skycheck" || cycles[0].Severity != protocol.DiagnosticSeverityError {
		t.Errorf("unexpected cycle diagnostic metadata: %+v", cycles[0])
	}

	// Verify UTF-16 column conversion with a non-BMP emoji before the symbol.
	// Line: `load(":defs.bzl", _x = "😀", "NOPE")` -> "😀" is 2 UTF-16 units (1 rune).
	utf16Src := "load(\"//:defs.bzl\", \"😀\", \"NOPE\")\n"
	utf16Diags := s.computeDiagnostics(t.Context(), pathToURI(pkgBuildPath), utf16Src)
	missing := findDiagnosticsByCode(utf16Diags, workspacecheck.CodeLoadMissingSymbol)
	if len(missing) < 2 {
		t.Fatalf("expected 2 %s diagnostics for UTF-16 line, got %+v", workspacecheck.CodeLoadMissingSymbol, utf16Diags)
	}
	// Check that "NOPE" starts at the UTF-16 offset of the symbol name (after opening quote, not rune offset).
	wantChar := uint32(utf16Len(`load("//:defs.bzl", "😀", "`))
	wantEnd := wantChar + uint32(len("NOPE"))
	var foundNope *protocol.Diagnostic
	for i := range missing {
		if strings.Contains(missing[i].Message, `"NOPE"`) {
			foundNope = &missing[i]
			break
		}
	}
	if foundNope == nil {
		t.Fatalf("missing diagnostic for NOPE: %+v", missing)
	}
	if foundNope.Range.Start.Character != wantChar || foundNope.Range.End.Character != wantEnd {
		t.Errorf("UTF-16 range = %d..%d, want %d..%d (diag: %+v)",
			foundNope.Range.Start.Character, foundNope.Range.End.Character, wantChar, wantEnd, *foundNope)
	}
}

func TestWorkspaceCheck_ModuleOverlayAndWatchedFilesInvalidation(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()

	modDev := "module(name = \"demo\")\nbazel_dep(name = \"dev_tool\", version = \"1.0.0\", dev_dependency = True)\n"
	modProd := "module(name = \"demo\")\nbazel_dep(name = \"dev_tool\", version = \"1.0.0\")\n"
	rulesSrc := "load(\"@dev_tool//:tool.bzl\", \"T\")\nload(\"//:lib.bzl\", \"FOO\")\nVAL = (T, FOO)\n"

	createTestFile(t, base, "MODULE.bazel", modDev)
	createTestFile(t, base, "BUILD.bazel", "")
	createTestFile(t, base, "lib.bzl", "FOO = 1\n")
	createTestFile(t, base, "pkg/rules.bzl", rulesSrc)

	modURI := pathToURI(filepath.Join(base, "MODULE.bazel"))
	libPath := filepath.Join(base, "lib.bzl")
	libURI := pathToURI(libPath)
	rulesURI := pathToURI(filepath.Join(base, "pkg", "rules.bzl"))

	s, out := projectServer(t)
	t.Cleanup(s.StopBackground)

	// Open pkg/rules.bzl: dev_dependency = True triggers bzlmod-dev-dep-leak.
	if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": rulesURI, "version": 1, "languageId": "starlark", "text": rulesSrc},
	}); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticJobIfPresent(t, s, rulesURI)
	diags, _ := latestPublishedDiagnostics(t, out, rulesURI)
	if !hasDiagnosticCode(diags, workspacecheck.CodeBzlmodDevDepLeak) {
		t.Fatalf("expected %s initially, got %+v", workspacecheck.CodeBzlmodDevDepLeak, diags)
	}

	// Open & edit MODULE.bazel in memory (unsaved) to drop dev_dependency = True.
	if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": modURI, "version": 1, "languageId": "starlark", "text": modDev},
	}); err != nil {
		t.Fatal(err)
	}
	sendDidChange(t, s, modURI, 2, `[{"text":`+mustJSON(t, modProd)+`}]`)
	waitDiagnosticJobIfPresent(t, s, rulesURI)
	diags, _ = latestPublishedDiagnostics(t, out, rulesURI)
	if hasDiagnosticCode(diags, workspacecheck.CodeBzlmodDevDepLeak) {
		t.Fatalf("expected %s to clear after unsaved MODULE.bazel edit, got %+v", workspacecheck.CodeBzlmodDevDepLeak, diags)
	}

	// Modify lib.bzl on disk and notify via workspace/didChangeWatchedFiles.
	if err := os.WriteFile(libPath, []byte("OTHER = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{
		"changes": []map[string]any{{"uri": libURI, "type": 2}},
	}); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticJobIfPresent(t, s, rulesURI)
	diags, _ = latestPublishedDiagnostics(t, out, rulesURI)
	if !hasDiagnosticCode(diags, workspacecheck.CodeLoadMissingSymbol) {
		t.Fatalf("expected %s after watched lib.bzl disk change, got %+v", workspacecheck.CodeLoadMissingSymbol, diags)
	}

	// Add .bazelignore on disk to ignore pkg/ and notify via workspace/didChangeWatchedFiles.
	ignorePath := filepath.Join(base, ".bazelignore")
	if err := os.WriteFile(ignorePath, []byte("pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lspCall(t, s, "workspace/didChangeWatchedFiles", map[string]any{
		"changes": []map[string]any{{"uri": pathToURI(ignorePath), "type": 1}},
	}); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticJobIfPresent(t, s, rulesURI)
	diags, _ = latestPublishedDiagnostics(t, out, rulesURI)
	if hasDiagnosticCode(diags, workspacecheck.CodeLoadMissingSymbol) {
		t.Fatalf("expected %s to clear after watched .bazelignore creation, got %+v", workspacecheck.CodeLoadMissingSymbol, diags)
	}
}

func TestWorkspaceCheck_DialectIsolation(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")

	wsCodes := map[string]bool{
		workspacecheck.CodeLoadPrivateSymbol:          true,
		workspacecheck.CodeLoadUnresolvedTarget:       true,
		workspacecheck.CodeLoadMissingSymbol:          true,
		workspacecheck.CodeBzlLoadVisibilityViolation: true,
		workspacecheck.CodeLoadCycle:                  true,
		workspacecheck.CodeBzlmodRepoNameMismatch:     true,
		workspacecheck.CodeBzlmodDevDepLeak:           true,
	}
	assertNoWorkspaceCodes := func(t *testing.T, label string, diags []protocol.Diagnostic) {
		t.Helper()
		for _, d := range diags {
			if code := diagnosticCodeString(d.Code); wsCodes[code] {
				t.Errorf("%s: unexpected Bazel workspacecheck diagnostic %q: %+v", label, code, d)
			}
		}
	}

	const triggerSrc = "load(\"//:missing.bzl\", \"_PRIV\", \"NOPE\")\nprint(_PRIV, NOPE)\n"

	t.Run("buck2 via .buckconfig", func(t *testing.T) {
		base := t.TempDir()
		createTestFile(t, base, ".buckconfig", "")
		createTestFile(t, base, "BUCK", triggerSrc)
		createTestFile(t, base, "defs.bzl", triggerSrc)
		s, _ := projectServer(t)
		t.Cleanup(s.StopBackground)
		assertNoWorkspaceCodes(t, "BUCK", s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "BUCK")), triggerSrc))
		assertNoWorkspaceCodes(t, "buck2 defs.bzl", s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "defs.bzl")), triggerSrc))
	})

	t.Run("buck2 via sky.toml", func(t *testing.T) {
		base := t.TempDir()
		createTestFile(t, base, "MODULE.bazel", "module(name = \"demo\")\n")
		createTestFile(t, base, "sky.toml", "[dialect]\ndefault = \"buck2\"\n")
		createTestFile(t, base, "defs.bzl", triggerSrc)
		s, _ := projectServer(t)
		t.Cleanup(s.StopBackground)
		assertNoWorkspaceCodes(t, "sky.toml buck2 defs.bzl", s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "defs.bzl")), triggerSrc))
	})

	t.Run("plain starlark", func(t *testing.T) {
		base := t.TempDir()
		createTestFile(t, base, "MODULE.bazel", "module(name = \"demo\")\n")
		createTestFile(t, base, "sky.toml", "[dialect]\ndefault = \"starlark\"\n")
		createTestFile(t, base, "defs.bzl", triggerSrc)
		createTestFile(t, base, "script.star", triggerSrc)

		ps, _ := projectServer(t)
		t.Cleanup(ps.StopBackground)
		assertNoWorkspaceCodes(t, "starlark defs.bzl", ps.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "defs.bzl")), triggerSrc))
		assertNoWorkspaceCodes(t, "script.star", ps.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "script.star")), triggerSrc))

		plain := NewServer(nil)
		assertNoWorkspaceCodes(t, "NewServer BUILD.bazel", plain.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "BUILD.bazel")), triggerSrc))
	})

	t.Run("custom defined dialect", func(t *testing.T) {
		base := t.TempDir()
		createTestFile(t, base, "MODULE.bazel", "module(name = \"demo\")\n")
		createTestFile(t, base, "custom.pyi", "dialect(name = \"custom\", files = [\"*.bzl\"])\n\ndef my_fn() -> None:\n    \"\"\"Custom builtin.\"\"\"\n")
		createTestFile(t, base, "sky.toml", "[dialect]\ndefinitions = [\"custom.pyi\"]\n")
		createTestFile(t, base, "defs.bzl", triggerSrc)
		s, _ := projectServer(t)
		t.Cleanup(s.StopBackground)
		assertNoWorkspaceCodes(t, "custom defs.bzl", s.computeDiagnostics(t.Context(), pathToURI(filepath.Join(base, "defs.bzl")), triggerSrc))
	})

	t.Run("non-file URI skipped", func(t *testing.T) {
		s, _ := projectServer(t)
		t.Cleanup(s.StopBackground)
		assertNoWorkspaceCodes(t, "untitled BUILD.bazel", s.computeDiagnostics(t.Context(), "untitled:BUILD.bazel", triggerSrc))
	})
}

func TestWorkspaceCheck_RespectsContextCancellation(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "MODULE.bazel", "module(name = \"demo\")\n")
	buildPath := filepath.Join(base, "BUILD.bazel")
	createTestFile(t, base, "BUILD.bazel", "load(\":missing.bzl\", \"X\")\nprint(X)\n")

	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := s.computeDiagnostics(ctx, pathToURI(buildPath), "load(\":missing.bzl\", \"X\")\nprint(X)\n"); got != nil {
		t.Errorf("expected nil diagnostics on cancelled context, got %+v", got)
	}
}

func TestWorkspaceCheck_ConcurrentRaceSafety(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()

	const buildSrc = "load(\":lib.bzl\", \"FOO\")\nprint(FOO)\n"
	createTestFile(t, base, "MODULE.bazel", "module(name = \"demo\")\n")
	createTestFile(t, base, "BUILD.bazel", buildSrc)
	createTestFile(t, base, "lib.bzl", "FOO = 1\n")

	buildURI := pathToURI(filepath.Join(base, "BUILD.bazel"))
	libURI := pathToURI(filepath.Join(base, "lib.bzl"))
	modURI := pathToURI(filepath.Join(base, "MODULE.bazel"))

	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)

	if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": buildURI, "version": 1, "languageId": "starlark", "text": buildSrc},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": libURI, "version": 1, "languageId": "starlark", "text": "FOO = 1\n"},
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Concurrent diagnostic readers.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = s.computeDiagnostics(t.Context(), buildURI, buildSrc)
			}
		}()
	}

	// Concurrent watched-file invalidations.
	wg.Add(1)
	go func() {
		defer wg.Done()
		params := json.RawMessage(`{"changes":[{"uri":"` + modURI + `","type":2},{"uri":"` + libURI + `","type":2}]}`)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, _ = s.Handle(t.Context(), &Request{Method: "workspace/didChangeWatchedFiles", Params: params})
		}
	}()

	// Concurrent document edits, saves, closes, and reopens.
	for i := 2; i < 60; i++ {
		if i%2 == 0 {
			sendDidChange(t, s, libURI, i, `[{"text":"BAR = 1\n"}]`)
		} else {
			sendDidChange(t, s, libURI, i, `[{"text":"FOO = 1\n"}]`)
		}
		if i%10 == 0 {
			_, _ = lspCall(t, s, "textDocument/didSave", map[string]any{
				"textDocument": map[string]any{"uri": libURI},
			})
		}
		if i%15 == 0 {
			_, _ = lspCall(t, s, "textDocument/didClose", map[string]any{
				"textDocument": map[string]any{"uri": libURI},
			})
			_, _ = lspCall(t, s, "textDocument/didOpen", map[string]any{
				"textDocument": map[string]any{"uri": libURI, "version": i, "languageId": "starlark", "text": "FOO = 1\n"},
			})
		}
	}

	close(stop)
	wg.Wait()
}

// The client sends no workspace/didChangeWatchedFiles, as after a git checkout
// under an editor without file watching. Only main.bzl is edited.
func TestWorkspaceCheck_DiskChangesWithoutFileEvents(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	root := t.TempDir()
	const mainSrc = "load(\":lib.bzl\", \"new\")\nload(\"@tool//:tool.bzl\", \"tool\")\n\nnew()\ntool()\n"
	const module = "module(name = \"m\")\nbazel_dep(name = \"tool\", version = \"1.0.0\""
	createTestFile(t, root, "MODULE.bazel", module+")\n")
	createTestFile(t, root, "BUILD.bazel", "")
	createTestFile(t, root, "lib.bzl", "def old():\n    pass\n")
	createTestFile(t, root, "main.bzl", mainSrc)
	mainURI := pathToURI(filepath.Join(root, "main.bzl"))
	libURI := pathToURI(filepath.Join(root, "lib.bzl"))

	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)
	open := func(uri, text string) {
		t.Helper()
		if _, err := lspCall(t, s, "textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "version": 1, "languageId": "starlark", "text": text},
		}); err != nil {
			t.Fatal(err)
		}
	}
	version := 1
	expect := func(step string, want ...string) {
		t.Helper()
		version++
		sendDidChange(t, s, mainURI, version, `[{"text":`+mustJSON(t, mainSrc)+`}]`)
		var got []string
		for _, d := range s.computeDiagnostics(t.Context(), mainURI, mainSrc) {
			if code := diagnosticCodeString(d.Code); strings.HasPrefix(code, "load-") || strings.HasPrefix(code, "bzlmod-") {
				got = append(got, code)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", step, got, want)
		}
	}
	open(mainURI, mainSrc)
	expect("lib.bzl without new", workspacecheck.CodeLoadMissingSymbol)
	createTestFile(t, root, "lib.bzl", "def new():\n    pass\n")
	expect("lib.bzl with new")
	if err := os.Remove(filepath.Join(root, "lib.bzl")); err != nil {
		t.Fatal(err)
	}
	expect("lib.bzl deleted", workspacecheck.CodeLoadUnresolvedTarget)
	createTestFile(t, root, "lib.bzl", "other = 1\n")
	expect("lib.bzl added again", workspacecheck.CodeLoadMissingSymbol)
	createTestFile(t, root, "MODULE.bazel", module+", dev_dependency = True)\n")
	expect("MODULE.bazel changed", workspacecheck.CodeLoadMissingSymbol, workspacecheck.CodeBzlmodDevDepLeak)

	// An open buffer stays ahead of a change on disk.
	open(libURI, "def new():\n    pass\n")
	expect("lib.bzl open", workspacecheck.CodeBzlmodDevDepLeak)
	createTestFile(t, root, "lib.bzl", "another = 1\n")
	expect("lib.bzl changed under its buffer", workspacecheck.CodeBzlmodDevDepLeak)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDidChangeWatchedFilesInvalidParams(t *testing.T) {
	s, _ := projectServer(t)
	t.Cleanup(s.StopBackground)
	_, err := s.Handle(t.Context(), &Request{
		Method: "workspace/didChangeWatchedFiles",
		Params: json.RawMessage(`"not-an-object"`),
	})
	var re *ResponseError
	if !errors.As(err, &re) || re.Code != CodeInvalidParams {
		t.Fatalf("err = %v, want CodeInvalidParams", err)
	}
}
