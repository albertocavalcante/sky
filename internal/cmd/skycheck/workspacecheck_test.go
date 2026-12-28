package skycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
)

func TestRun_WorkspaceCrossFileChecks(t *testing.T) {
	files := map[string]string{
		"MODULE.bazel": `module(name = "demo")
bazel_dep(name = "rules_foo", version = "1.0.0", repo_name = "my_foo")
bazel_dep(name = "dev_tool", version = "1.0.0", dev_dependency = True)
`,
		"BUILD.bazel": "",
		"defs.bzl":    "GOOD = 1\n_PRIV = 2\n",
		"priv.bzl":    "visibility(\"private\")\nSECRET = 1\n",
		"cyc_a.bzl":   "load(\":cyc_b.bzl\", \"B\")\nA = B\n",
		"cyc_b.bzl":   "load(\":cyc_a.bzl\", \"A\")\nB = A\n",
		"pkg/BUILD.bazel": `load("//:defs.bzl", "_PRIV", "GOOOD")
load("//:missing.bzl", "M")
load("//:priv.bzl", "SECRET")
load("@rules_foo//:foo.bzl", "F")
print(_PRIV, GOOOD, M, SECRET, F)
`,
		"pkg/rules.bzl": `load("@dev_tool//:tool.bzl", "T")
VAL = T
`,
	}

	dir := t.TempDir()
	writeTree(t, dir, files)

	// 1. JSON output
	var jsonOut, jsonErr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--json", dir}, nil, &jsonOut, &jsonErr)
	if code != exitError {
		t.Fatalf("json exit = %d, want %d\nstderr: %s\nstdout: %s", code, exitError, jsonErr.String(), jsonOut.String())
	}
	var report jsonOutput
	if err := json.Unmarshal(jsonOut.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, jsonOut.String())
	}

	gotCodes := make(map[string]bool)
	for _, d := range report.Diagnostics {
		gotCodes[d.Code] = true
	}
	wantCodes := []string{
		workspacecheck.CodeLoadPrivateSymbol,
		workspacecheck.CodeLoadUnresolvedTarget,
		workspacecheck.CodeLoadMissingSymbol,
		workspacecheck.CodeBzlLoadVisibilityViolation,
		workspacecheck.CodeLoadCycle,
		workspacecheck.CodeBzlmodRepoNameMismatch,
		workspacecheck.CodeBzlmodDevDepLeak,
	}
	for _, want := range wantCodes {
		if !gotCodes[want] {
			t.Errorf("JSON output missing diagnostic code %q; got %+v", want, report.Diagnostics)
		}
	}

	// 2. Text output
	var textOut, textErr bytes.Buffer
	textCode := RunWithIO(context.Background(), []string{dir}, nil, &textOut, &textErr)
	if textCode != exitError {
		t.Fatalf("text exit = %d, want %d\nstderr: %s", textCode, exitError, textErr.String())
	}
	for _, want := range wantCodes {
		if !strings.Contains(textOut.String(), "["+want+"]") {
			t.Errorf("text output missing [%s]:\n%s", want, textOut.String())
		}
	}

	// 3. SARIF output registers all 7 rules and emits results for all 7 codes.
	var sarifOut, sarifErr bytes.Buffer
	sarifCode := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + dir, dir}, nil, &sarifOut, &sarifErr)
	if sarifCode != exitError {
		t.Fatalf("sarif exit = %d, want %d\nstderr: %s", sarifCode, exitError, sarifErr.String())
	}
	var sarifDoc struct {
		Runs []struct {
			Tool struct {
				Driver struct {
					Rules []struct {
						ID string `json:"id"`
					} `json:"rules"`
				} `json:"driver"`
			} `json:"tool"`
			Results []struct {
				RuleID string `json:"ruleId"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(sarifOut.Bytes(), &sarifDoc); err != nil {
		t.Fatalf("unmarshal sarif: %v\n%s", err, sarifOut.String())
	}
	if len(sarifDoc.Runs) != 1 {
		t.Fatalf("expected 1 SARIF run, got %d", len(sarifDoc.Runs))
	}
	ruleIDs := make(map[string]bool)
	for _, r := range sarifDoc.Runs[0].Tool.Driver.Rules {
		ruleIDs[r.ID] = true
	}
	resultIDs := make(map[string]bool)
	for _, r := range sarifDoc.Runs[0].Results {
		resultIDs[r.RuleID] = true
	}
	for _, want := range wantCodes {
		if !ruleIDs[want] {
			t.Errorf("SARIF tool.driver.rules missing %q", want)
		}
		if !resultIDs[want] {
			t.Errorf("SARIF results missing %q", want)
		}
	}
}

func TestRun_WorkspaceCheckRespectsDialectAndBazelIgnore(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"MODULE.bazel":        `module(name = "demo")`,
		".bazelignore":        "ignored\n",
		"BUILD.bazel":         "",
		"ignored/BUILD.bazel": "load(\"//:missing.bzl\", \"X\")\nprint(X)\n",
		"buck_style/defs.bzl": "load(\"//:missing.bzl\", \"X\")\nY = X\n",
		"sub/MODULE.bazel":    `module(name = "sub")`,
		"sub/BUILD.bazel":     "",
		"sub/lib.bzl":         "OK = 1\n",
		"sub/pkg/BUILD.bazel": "load(\"//:lib.bzl\", \"OK\")\nprint(OK)\n",
	})

	// Running with --dialect=buck2 skips Bazel workspace checks.
	var out, errBuf bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--dialect=buck2", "--json", filepath.Join(dir, "buck_style/defs.bzl")}, nil, &out, &errBuf)
	if code != exitOK {
		t.Fatalf("buck2 exit = %d, want 0\nout: %s\nerr: %s", code, out.String(), errBuf.String())
	}

	// Ignored file and nested valid workspace are clean in Bazel mode.
	out.Reset()
	errBuf.Reset()
	code = RunWithIO(context.Background(), []string{
		"--json",
		filepath.Join(dir, "ignored/BUILD.bazel"),
		filepath.Join(dir, "sub/pkg/BUILD.bazel"),
	}, nil, &out, &errBuf)
	if code != exitOK {
		t.Fatalf("ignored+sub exit = %d, want 0\nout: %s\nerr: %s", code, out.String(), errBuf.String())
	}
}

func TestRun_WorkspaceCheckDevDepLeakSeverityFlags(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	writeTree(t, dir, map[string]string{
		"MODULE.bazel":  "module(name = \"demo\")\nbazel_dep(name = \"dev_dep\", version = \"1.0.0\", dev_dependency = True)\n",
		"pkg/rules.bzl": "load(\"@dev_dep//:defs.bzl\", \"rule_x\")\nMY_RULE = rule_x\n",
	})

	// Default: warning -> exitWarning (2).
	var out, errBuf bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--json", "pkg/rules.bzl"}, nil, &out, &errBuf); code != exitWarning {
		t.Fatalf("default exit = %d, want %d\nout: %s\nerr: %s", code, exitWarning, out.String(), errBuf.String())
	}

	// --quiet suppresses warnings -> exitOK (0).
	out.Reset()
	errBuf.Reset()
	if code := RunWithIO(context.Background(), []string{"--quiet", "--json", "pkg/rules.bzl"}, nil, &out, &errBuf); code != exitOK {
		t.Fatalf("quiet exit = %d, want %d\nout: %s\nerr: %s", code, exitOK, out.String(), errBuf.String())
	}

	// --warnings-as-errors promotes to error -> exitError (1).
	out.Reset()
	errBuf.Reset()
	if code := RunWithIO(context.Background(), []string{"--warnings-as-errors", "--json", "pkg/rules.bzl"}, nil, &out, &errBuf); code != exitError {
		t.Fatalf("werror exit = %d, want %d\nout: %s\nerr: %s", code, exitError, out.String(), errBuf.String())
	}
	var report jsonOutput
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(report.Diagnostics))
	for i, d := range report.Diagnostics {
		got[i] = d.Severity + ":" + d.Code
	}
	if !slices.Equal(got, []string{"error:" + workspacecheck.CodeBzlmodDevDepLeak}) {
		t.Errorf("got %v, want [error:%s]", got, workspacecheck.CodeBzlmodDevDepLeak)
	}

	// Ensure unused os import check isn't triggered (verify file exists sanity).
	if _, err := os.Stat(filepath.Join(dir, "MODULE.bazel")); err != nil {
		t.Fatal(err)
	}
}
