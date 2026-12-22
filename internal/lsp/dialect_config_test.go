package lsp

import (
	"path/filepath"
	"slices"
	"testing"
)

// The editor accepts a [dialect] table and applies the lint rules beside it, but
// it does not use the dialects yet (#456, phase 2): it still treats a .bzl file as
// Bazel's, where the command follows the table. The documentation says so.
func TestDialectConfigIsAcceptedAndNotUsed(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	base := t.TempDir()
	createTestFile(t, base, "sky.toml", "[lint]\ndisable = [\"module-docstring\", \"unused-variable\"]\n\n[dialect]\ndefault = \"buck2\"\n\n[[dialect.rules]]\npaths = [\"x\"]\nuse = \"bazel\"\n")
	createTestFile(t, base, "a.bzl", lintConfigSource)
	s, out := publishRecorder(t)
	path := filepath.Join(base, "a.bzl")
	if got := editorRules(t, s, path); !slices.Equal(got, []string{"load"}) {
		t.Errorf("rules = %v, want those that the file selects", got)
	}
	if got := messages(t, out); len(got) != 0 {
		t.Errorf("messages = %q, want none", got)
	}
	// With the file names of the command, as skyls runs it.
	driver, problem := newBazelLintServer().lintDrivers.forDir(base)
	if problem != "" {
		t.Fatal(problem)
	}
	findings, err := driver.RunContent(path, []byte("def f(name):\n    \"\"\"D.\"\"\"\n    native.java_library(name = name)\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Rule != "native-java-library" {
		t.Errorf("findings = %+v, want the Bazel rule: update the documentation when the editor uses the dialects", findings)
	}
}
