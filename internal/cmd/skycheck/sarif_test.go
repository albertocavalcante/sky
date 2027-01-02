package skycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestSARIFCommand(t *testing.T) {
	for _, clean := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "space #.star")
		source := "print(missing)\n"
		want := exitError
		if clean {
			source = "x = 1\n"
			want = exitOK
		}
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + filepath.Dir(path), path}, nil, &out, &stderr)
		if code != want {
			t.Fatalf("exit %d: %s", code, stderr.String())
		}
		var report struct {
			Version string
			Runs    []struct{ Results []json.RawMessage }
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("not SARIF: %v: %s", err, out.String())
		}
		if report.Version != "2.1.0" || len(report.Runs) != 1 {
			t.Fatal("invalid SARIF envelope")
		}
		if clean && report.Runs[0].Results == nil {
			t.Fatal("clean scan must contain results array")
		}
		if !clean && len(report.Runs[0].Results) == 0 {
			t.Fatal("lost finding")
		}
	}
}

func TestSARIFResolveError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.star")
	if err := os.WriteFile(path, []byte("x = 1\nx = 2\nprint(missing)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + filepath.Dir(path), path}, nil, &out, &stderr); code != exitError {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{`"ruleId": "resolve-error"`, `"id": "resolve-error"`, `"ruleId": "undefined"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("SARIF report lacks %s:\n%s", want, out.String())
		}
	}
}

func TestSARIFRootAndPartialFailure(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "main.star"), []byte("print(missing)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + root, "main.star", "missing.star"}, nil, &out, &stderr)
	if code != exitError {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if out.Len() != 0 || !strings.Contains(stderr.String(), "missing.star") {
		t.Fatalf("partial scan wrote SARIF: stdout %q stderr %q", out.String(), stderr.String())
	}
}

// An empty discovery must not produce a successful upload that closes old alerts.
func TestSARIFNoDiscoveredFiles(t *testing.T) {
	for _, path := range []string{".", "missing.star"} {
		t.Run(path, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var out, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{"--format=sarif", path}, nil, &out, &stderr)
			if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), "no files") {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
			}
		})
	}
}

// unusedLoad has one "unused" warning at 1:17 and no errors.
const unusedLoad = "load(\"a.star\", \"unused\")\n"

// TestSARIFDegradedInputs covers inputs that sarif-go cannot represent
// directly. Omitted findings reject the report; coarser locations remain
// exportable with the same exit code as text mode.
func TestSARIFDegradedInputs(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		// setup may skip the test or change directory; it returns the
		// --sarif-root value and the paths to check.
		setup       func(t *testing.T, dir string) (root string, args []string)
		wantResults []string // "uri:line:column rule"; column 0 means line-only
		wantNotes   []string // one substring per expected notification
	}{
		{
			name:        "non-UTF-8 source keeps line-only results",
			files:       map[string]string{"ok.star": unusedLoad, "latin1.star": "# caf\xe9\n" + unusedLoad},
			wantResults: []string{"latin1.star:2:0 unused", "ok.star:1:17 unused"},
		},
		{
			name:  "file outside the root becomes a notification",
			files: map[string]string{"root/ok.star": unusedLoad, "other/x.star": unusedLoad},
			setup: func(*testing.T, string) (string, []string) {
				return "root", []string{"root/ok.star", "other/x.star"}
			},
			wantResults: []string{"ok.star:1:17 unused"},
			wantNotes:   []string{"other/x.star:1: warning unused not exported as a SARIF result (file is outside --sarif-root"},
		},
		{
			name:  "root through a symlink",
			files: map[string]string{"real/ok.star": unusedLoad},
			setup: func(t *testing.T, dir string) (string, []string) {
				link := filepath.Join(dir, "link")
				if err := os.Symlink(filepath.Join(dir, "real"), link); err != nil {
					t.Skipf("cannot create symlink: %v", err)
				}
				t.Chdir(filepath.Join(dir, "real"))
				return link, []string{"ok.star"}
			},
			wantResults: []string{"ok.star:1:17 unused"},
		},
		{
			// Like --sarif-root=$(pwd -P) under macOS /var -> /private/var.
			name:  "physical root with a logical working directory",
			files: map[string]string{"real/ok.star": unusedLoad},
			setup: func(t *testing.T, dir string) (string, []string) {
				link := filepath.Join(dir, "link")
				if err := os.Symlink(filepath.Join(dir, "real"), link); err != nil {
					t.Skipf("cannot create symlink: %v", err)
				}
				t.Chdir(link)
				physical, err := filepath.EvalSymlinks(link)
				if err != nil {
					t.Fatal(err)
				}
				return physical, []string{"ok.star"}
			},
			wantResults: []string{"ok.star:1:17 unused"},
		},
		{
			name:        "lone carriage return is a SARIF line break",
			files:       map[string]string{"cr.star": "load(\"a.star\",\r\"unused\")\n"},
			wantResults: []string{"cr.star:2:2 unused"},
		},
		{
			name:        "colon in a file name",
			files:       map[string]string{"ok.star": unusedLoad, "col/a:b.star": unusedLoad},
			setup:       skipOnWindows,
			wantResults: []string{"ok.star:1:17 unused"},
			wantNotes:   []string{`col/a:b.star:1: warning unused not exported as a SARIF result (file name contains ":"`},
		},
		{
			name:        "backslash in a file name",
			files:       map[string]string{"ok.star": unusedLoad, `bs/a\b.star`: unusedLoad},
			setup:       skipOnWindows,
			wantResults: []string{"ok.star:1:17 unused"},
			wantNotes:   []string{`bs/a\b.star:1: warning unused not exported as a SARIF result (file name contains "\"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			writeTree(t, dir, tt.files)
			root, args := ".", []string{"."}
			if tt.setup != nil {
				root, args = tt.setup(t, dir)
			}
			var text bytes.Buffer
			want := RunWithIO(context.Background(), args, nil, &text, &text)

			var out, stderr bytes.Buffer
			code := RunWithIO(context.Background(), append([]string{"--format=sarif", "--sarif-root=" + root}, args...), nil, &out, &stderr)
			if len(tt.wantNotes) > 0 && strings.Contains(tt.wantNotes[0], "not exported as a SARIF result") {
				if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), tt.wantNotes[0]) {
					t.Fatalf("omitted finding: exit %d stdout %q stderr %q", code, out.String(), stderr.String())
				}
				return
			}
			if code != want || code != exitWarning {
				t.Fatalf("SARIF exit %d, text exit %d, want %d; stderr: %s\ntext: %s", code, want, exitWarning, stderr.String(), text.String())
			}
			got := parseSARIF(t, out.Bytes())
			if !slices.Equal(got.results, tt.wantResults) {
				t.Errorf("results = %q, want %q", got.results, tt.wantResults)
			}
			if len(got.notes) != len(tt.wantNotes) {
				t.Fatalf("notifications = %q, want %d", got.notes, len(tt.wantNotes))
			}
			for i, want := range tt.wantNotes {
				if !strings.Contains(got.notes[i], want) {
					t.Errorf("notification %d = %q, want it to contain %q", i, got.notes[i], want)
				}
			}
			if got.success != (len(tt.wantNotes) == 0) {
				t.Errorf("executionSuccessful = %v with %d notifications", got.success, len(got.notes))
			}
		})
	}
}

func TestSARIFFlagErrors(t *testing.T) {
	tests := []struct {
		name, stderr string
		args         []string
	}{
		{"json conflicts with SARIF", "--json conflicts with --format", []string{"--json", "--format=sarif", "."}},
		{"unknown format", "unknown format: sarif2", []string{"--format=sarif2", "."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := RunWithIO(context.Background(), tt.args, nil, &out, &stderr)
			if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), tt.stderr) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
			}
		})
	}
}

func skipOnWindows(t *testing.T, _ string) (string, []string) {
	if runtime.GOOS == "windows" {
		t.Skip("file name cannot be created on Windows")
	}
	return ".", []string{"."}
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			if strings.Contains(name, ":") { // not a file name on every system
				t.Skipf("cannot create %q here: %v", name, err)
			}
			t.Fatal(err)
		}
	}
}

// Files of two hosts in one directory make the dialect a guess. The report says so.
func TestSARIFSaysThatTheDialectIsAGuess(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	t.Chdir(t.TempDir())
	for _, name := range []string{"p/.buckconfig", "p/MODULE.bazel", "p/a.bzl", "p/b.bzl", "q/.buckconfig", "q/WORKSPACE", "q/a.bzl"} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for flag, want := range map[string]int{"--quiet=false": 1, "--dialect=bazel": 0} {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"--format=sarif", flag, "."}, nil, &stdout, &stderr)
		got := parseSARIF(t, stdout.Bytes())
		if code != exitOK || !got.success || len(got.notes) != want || strings.Count(stdout.String(), `"level": "note"`) != want || stderr.Len() != 0 {
			t.Errorf("%s: exit %d, %+v, stderr %q", flag, code, got, stderr.String())
		}
		for _, note := range got.notes {
			if !strings.HasPrefix(note, "found p/.buckconfig and p/MODULE.bazel (one of 2 such directories), so .bzl and BUILD files there ") {
				t.Errorf("note: %q", note)
			}
		}
	}
}

type sarifSummary struct {
	results []string
	notes   []string
	success bool
}

func parseSARIF(t *testing.T, data []byte) sarifSummary {
	t.Helper()
	var log struct {
		Version string `json:"version"`
		Runs    []struct {
			Results []struct {
				RuleID    string `json:"ruleId"`
				Locations []struct {
					PhysicalLocation struct {
						ArtifactLocation struct {
							URI string `json:"uri"`
						} `json:"artifactLocation"`
						Region struct {
							StartLine   int `json:"startLine"`
							StartColumn int `json:"startColumn"`
						} `json:"region"`
					} `json:"physicalLocation"`
				} `json:"locations"`
			} `json:"results"`
			Invocations []struct {
				ExecutionSuccessful        bool `json:"executionSuccessful"`
				ToolExecutionNotifications []struct {
					Message struct {
						Text string `json:"text"`
					} `json:"message"`
				} `json:"toolExecutionNotifications"`
			} `json:"invocations"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(data, &log); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, data)
	}
	if log.Version != "2.1.0" || len(log.Runs) != 1 || len(log.Runs[0].Invocations) != 1 {
		t.Fatalf("not a single-run SARIF 2.1.0 log:\n%s", data)
	}
	run := log.Runs[0]
	s := sarifSummary{results: []string{}, success: run.Invocations[0].ExecutionSuccessful}
	for _, r := range run.Results {
		loc := r.Locations[0].PhysicalLocation
		s.results = append(s.results, fmt.Sprintf("%s:%d:%d %s", loc.ArtifactLocation.URI, loc.Region.StartLine, loc.Region.StartColumn, r.RuleID))
	}
	for _, n := range run.Invocations[0].ToolExecutionNotifications {
		s.notes = append(s.notes, n.Message.Text)
	}
	return s
}

func TestSARIFIncompleteInputProducesNoReport(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "good.star")
	bad := filepath.Join(root, "bad.star")
	if err := os.WriteFile(good, []byte("x = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("def (\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{{good, filepath.Join(root, "missing.star")}, {good, bad}} {
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), append([]string{"--format=sarif"}, paths...), nil, &out, &stderr)
		if code != exitError || out.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("paths %v: exit %d stdout %q stderr %q", paths, code, out.String(), stderr.String())
		}
	}
}

// Reports are uploaded and shared, so they must not tell where the checkout is.
func TestSARIFDoesNotHoldTheCheckoutPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for name, content := range map[string]string{".buckconfig": "", "MODULE.bazel": "", "a.bzl": "missing\n"} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"a.bzl"}, {root}, {"--sarif-root=" + root, filepath.Join(root, "a.bzl")}} {
		var out, stderr bytes.Buffer
		RunWithIO(context.Background(), append([]string{"--format=sarif"}, args...), nil, &out, &stderr)
		got := parseSARIF(t, out.Bytes())
		if !slices.ContainsFunc(got.results, func(r string) bool { return strings.HasPrefix(r, "a.bzl:1:") }) || len(got.notes) != 1 {
			t.Errorf("%v: %+v", args, got)
		}
		if text := filepath.ToSlash(out.String()); strings.Contains(text, filepath.Base(filepath.Dir(root))) || !strings.Contains(text, "%SRCROOT%") {
			t.Errorf("%v: %s", args, text)
		}
	}
}

func TestSARIFBOMFirstLineColumns(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "bom.star")
	if err := os.WriteFile(path, []byte("\ufeffmissing\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + root, path}, nil, &out, &stderr); code != exitError {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	got := parseSARIF(t, out.Bytes())
	if !slices.Contains(got.results, "bom.star:1:2 undefined") {
		t.Fatalf("results=%v", got.results)
	}
}

func TestSARIFBazelContractRulesRegistered(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"MODULE.bazel": `module(name = "demo")` + "\n",
		"BUILD.bazel":  `filegroup(name = "fg", srcs = [":a.txt", "a.txt"])` + "\n",
		"defs.bzl": `
MyInfo = provider(fields = ["a"])

def _bad_sig():
    return []

def _impl(ctx):
    out = ctx.actions.declare_file("out")
    ctx.actions.run(executable = ctx.attr.tool, outputs = [out])
    ctx.download(url = "https://example.com", output = "x")
    _ = MyInfo(unknown_kw = 1)
    return [ctx.file.tool, ctx.attr.missing]

r_bad = rule(implementation = _bad_sig)
r = rule(
    implementation = _impl,
    attrs = {"tool": attr.label(executable = True), "src": attr.label(cfg = "data")},
)
`,
	})
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + root, filepath.Join(root, "BUILD.bazel"), filepath.Join(root, "defs.bzl")}, nil, &out, &stderr)
	if code != exitError {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	wantRuleIDs := []string{
		"attr-executable-missing-cfg",
		"attr-invalid-cfg",
		"duplicate-label-in-list",
		"rule-attr-accessor-mismatch",
		"rule-unknown-attr",
		"run-executable-is-target",
		"ctx-repo-ctx-confusion",
		"provider-unknown-field",
		"callback-signature-mismatch",
	}
	text := out.String()
	for _, id := range wantRuleIDs {
		if !strings.Contains(text, `"ruleId": "`+id+`"`) {
			t.Errorf("SARIF lacks result ruleId %q:\n%s", id, text)
		}
		if !strings.Contains(text, `"id": "`+id+`"`) {
			t.Errorf("SARIF lacks tool driver rule definition %q:\n%s", id, text)
		}
	}
}

func TestSARIFDuplicateDictKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dup.bzl")
	if err := os.WriteFile(path, []byte("d = {\"a\": 1, \"a\": 2}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + filepath.Dir(path), path}, nil, &out, &stderr); code != exitError {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{`"ruleId": "duplicate-dict-key"`, `"id": "duplicate-dict-key"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("SARIF report lacks %s:\n%s", want, out.String())
		}
	}
	got := parseSARIF(t, out.Bytes())
	if !slices.Contains(got.results, "dup.bzl:1:14 duplicate-dict-key") {
		t.Errorf("results = %v, want dup.bzl:1:14 duplicate-dict-key", got.results)
	}
}
