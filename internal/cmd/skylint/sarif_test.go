package skylint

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
	path := filepath.Join(t.TempDir(), "main.star")
	if err := os.WriteFile(path, []byte("load(\"a.star\", \"unused\")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + filepath.Dir(path), path}, nil, &out, &stderr)
	if code != exitWarning {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var report struct {
		Version string
		Runs    []struct{ Results []json.RawMessage }
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Version != "2.1.0" || len(report.Runs) != 1 || len(report.Runs[0].Results) == 0 {
		t.Fatal("lost findings")
	}
}

// An empty discovery must not produce a successful upload that closes old alerts.
func TestSARIFEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	var text bytes.Buffer
	if code := RunWithIO(context.Background(), []string{root}, nil, &text, &text); code != exitOK {
		t.Fatalf("text exit = %d", code)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=sarif", "--sarif-root=" + root, root}, nil, &out, &stderr)
	if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), "no files") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
}

// unusedLoad has a fixable "load" warning at 1:17 and no errors.
const unusedLoad = "load(\"a.star\", \"unused\")\n"

// TestSARIFDegradedInputs covers inputs that sarif-go cannot represent
// directly. Omitted findings reject the report; omitted fixes remain
// notifications alongside the finding.
func TestSARIFDegradedInputs(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		// setup may skip the test or adjust the tree; it returns the
		// --sarif-root value and the paths to lint.
		setup       func(t *testing.T, dir string) (root string, args []string)
		wantResults []string // "uri:line:column rule"; column 0 means line-only
		wantNotes   []string // one substring per expected notification
	}{
		{
			name:        "non-UTF-8 source keeps line-only results",
			files:       map[string]string{"ok.bzl": unusedLoad, "latin1.bzl": "# caf\xe9\n" + unusedLoad},
			wantResults: []string{"latin1.bzl:2:0 load", "ok.bzl:1:17 load"},
			wantNotes:   []string{"latin1.bzl:2: suggested fix for load omitted from SARIF: source is not valid UTF-8"},
		},
		{
			name:  "file outside the root becomes a notification",
			files: map[string]string{"root/ok.star": unusedLoad, "other/x.star": unusedLoad},
			setup: func(*testing.T, string) (string, []string) {
				return "root", []string{"root/ok.star", "other/x.star"}
			},
			wantResults: []string{"ok.star:1:17 load"},
			wantNotes:   []string{"other/x.star:1: warning load not exported as a SARIF result (file is outside --sarif-root"},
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
			wantResults: []string{"ok.star:1:17 load"},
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
			wantResults: []string{"ok.star:1:17 load"},
		},
		{
			name:        "lone carriage return is a SARIF line break",
			files:       map[string]string{"cr.star": "load(\"a.star\",\r\"unused\")\n"},
			wantResults: []string{"cr.star:2:2 load"},
		},
		{
			name:        "colon in a file name",
			files:       map[string]string{"ok.star": unusedLoad, "col/a:b.star": unusedLoad},
			setup:       skipOnWindows,
			wantResults: []string{"ok.star:1:17 load"},
			wantNotes:   []string{`col/a:b.star:1: warning load not exported as a SARIF result (file name contains ":"`},
		},
		{
			name:        "backslash in a file name",
			files:       map[string]string{"ok.star": unusedLoad, `bs/a\b.star`: unusedLoad},
			setup:       skipOnWindows,
			wantResults: []string{"ok.star:1:17 load"},
			wantNotes:   []string{`bs/a\b.star:1: warning load not exported as a SARIF result (file name contains "\"`},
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
			// Leave only the load rule, so results are exact.
			base := []string{"--disable=module-docstring"}
			var text bytes.Buffer
			want := RunWithIO(context.Background(), append(slices.Clone(base), args...), nil, &text, &text)

			var out, stderr bytes.Buffer
			code := RunWithIO(context.Background(), append(append(slices.Clone(base), "--format=sarif", "--sarif-root="+root), args...), nil, &out, &stderr)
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

func TestSARIFFixReportsRemainingFindings(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeTree(t, dir, map[string]string{"main.bzl": unusedLoad + "x = 1\n"})
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--fix", "--format=sarif", "main.bzl"}, nil, &out, &stderr)
	if code != exitWarning {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	got := parseSARIF(t, out.Bytes())
	// The fix deletes the whole load statement line, as buildifier does.
	if !slices.Equal(got.results, []string{"main.bzl:1:1 module-docstring"}) || len(got.notes) != 0 {
		t.Fatalf("after --fix: results %q notes %q", got.results, got.notes)
	}
	content, err := os.ReadFile(filepath.Join(dir, "main.bzl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "unused") {
		t.Fatalf("fix not applied: %q", content)
	}
}

func TestSARIFFlagErrors(t *testing.T) {
	tests := []struct {
		name, stderr string
		args         []string
	}{
		{"diff conflicts with SARIF", "--format=sarif cannot be combined with --diff", []string{"--format=sarif", "--fix", "--diff", "."}},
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

func TestSARIFMissingPathProducesNoReport(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=sarif", "missing.star"}, nil, &out, &stderr)
	if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), "missing.star") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
}

func skipOnWindows(t *testing.T, _ string) (string, []string) {
	t.Helper()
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

// Files of two hosts in one directory make the dialect a guess. The report says so.
func TestSARIFSaysThatTheDialectIsAGuess(t *testing.T) {
	enterTree(t, map[string]string{"p/.buckconfig": "", "p/MODULE.bazel": "", "p/a.bzl": buck2Macro, "p/x/b.bzl": buck2Macro})
	const want = "found p/.buckconfig and p/MODULE.bazel, so .bzl and BUILD files there are only taken for Bazel's; "
	for _, args := range [][]string{{"."}, {"--fix", "."}} {
		_, stdout, _ := lint(append([]string{"--format=sarif", "--disable=module-docstring"}, args...)...)
		got := parseSARIF(t, []byte(stdout))
		if !got.success || len(got.notes) != 1 || !strings.HasPrefix(got.notes[0], want) || strings.Count(stdout, `"level": "note"`) != 1 {
			t.Errorf("%v: %+v", args, got)
		}
	}
	// Outside of the root, the note does not tell where the files are.
	_, stdout, _ := lint("--format=sarif", "--disable=all", "--sarif-root=p/x", "p/x")
	if got := parseSARIF(t, []byte(stdout)); len(got.notes) != 1 || !strings.HasPrefix(got.notes[0], "found .buckconfig and MODULE.bazel, so ") {
		t.Errorf("--sarif-root: %+v", got)
	}
	_, stdout, _ = lint("--format=sarif", "--dialect=bazel", ".")
	if got := parseSARIF(t, []byte(stdout)); !got.success || len(got.notes) != 0 {
		t.Errorf("--dialect: %+v", got)
	}
}

// Reports are uploaded and shared, so they must not tell where the checkout is.
func TestSARIFDoesNotHoldTheCheckoutPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	// One note about the guessed dialect, one about a fix that SARIF cannot hold.
	writeTree(t, root, map[string]string{".buckconfig": "", "MODULE.bazel": "", "a.bzl": unusedLoad, "sub/MODULE.bazel": "", "sub/b.bzl": "# caf\xe9\n" + unusedLoad})
	for _, args := range [][]string{{"."}, {root}, {"--sarif-root=" + root, filepath.Join(root, "a.bzl"), filepath.Join(root, "sub", "b.bzl")}} {
		var out, stderr bytes.Buffer
		RunWithIO(context.Background(), append([]string{"--format=sarif", "--disable=module-docstring"}, args...), nil, &out, &stderr)
		got := parseSARIF(t, out.Bytes())
		if !slices.ContainsFunc(got.results, func(r string) bool { return strings.HasPrefix(r, "a.bzl:1:") }) || len(got.notes) != 2 {
			t.Errorf("%v: %+v", args, got)
		}
		if text := filepath.ToSlash(out.String()); strings.Contains(text, filepath.Base(filepath.Dir(root))) || !strings.Contains(text, "%SRCROOT%") {
			t.Errorf("%v: %s", args, text)
		}
	}
}

func TestSARIFCleanScannedFileStillProducesReport(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "clean.star")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=sarif", "--disable=module-docstring", path}, nil, &out, &stderr)
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	got := parseSARIF(t, out.Bytes())
	if !got.success || len(got.results) != 0 || len(got.notes) != 0 {
		t.Fatalf("clean scan report: %+v", got)
	}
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
