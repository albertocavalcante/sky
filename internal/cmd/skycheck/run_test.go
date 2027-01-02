package skycheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
)

// expandPath expands a path to a list of files to check.
// If path is a directory, it recursively finds all Starlark files.
func expandPath(path string, excludes ...string) ([]string, error) {
	return expandPathWithPolicy(context.Background(), classifier.NewDefaultClassifier(), path, nil, false, excludes...)
}

func TestRunCancelledContextDoesNotPublishResults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.star")
	if err := os.WriteFile(path, []byte("x = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, format := range []string{"text", "sarif"} {
		var out, stderr bytes.Buffer
		code := RunWithIO(ctx, []string{"--format=" + format, path}, nil, &out, &stderr)
		if code != exitError || out.Len() != 0 || !strings.Contains(stderr.String(), context.Canceled.Error()) {
			t.Fatalf("%s: exit %d stdout %q stderr %q", format, code, out.String(), stderr.String())
		}
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(ctx, []string{"--help"}, nil, &out, &stderr); code != exitOK || !strings.Contains(out.String(), "Usage:") || stderr.Len() != 0 {
		t.Fatalf("help exit %d stderr %q", code, stderr.String())
	}
}

// The code after a NUL byte was neither checked nor run.
func TestNULByteIsASyntaxError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.star")
	if err := os.WriteFile(path, []byte("x = 1\n\x00\ny = undefined_name\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(t.Context(), []string{path}, nil, &out, &stderr)
	if code == exitOK || !strings.Contains(out.String()+stderr.String(), "unexpected input character") {
		t.Fatalf("exit %d stdout %q stderr %q", code, out.String(), stderr.String())
	}
}

type cancelDuringWalk struct {
	context.Context
	checks int
}

func (c *cancelDuringWalk) Err() error {
	c.checks++
	if c.checks >= 3 {
		return context.Canceled
	}
	return nil
}

func TestExpandPathStopsOnCancellation(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.star", "b.star", "c.star"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x = 1\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := &cancelDuringWalk{Context: context.Background()}
	_, err := expandPathWithPolicy(ctx, classifier.NewDefaultClassifier(), root, nil, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestRun_Version(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-version"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-version) returned %d, want 0", code)
	}
	if stdout.Len() == 0 {
		t.Error("RunWithIO(-version) produced no output")
	}
}

func TestRun_Help(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-help"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-help) returned %d, want 0", code)
	}
}

func TestRun_CheckValidFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "valid.star")
	content := `def greet(name):
    return "Hello, " + name

result = greet("world")
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(valid file) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_CheckInvalidFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "invalid.star")
	content := `def foo():
    return undefined_variable
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	// Should fail for undefined variable
	if code == 0 {
		t.Error("RunWithIO(invalid file) returned 0, want non-zero")
	}
}

func TestRun_CheckSyntaxError(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "syntax.star")
	content := `def foo(
    # missing closing paren
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	if code == 0 {
		t.Error("RunWithIO(syntax error) returned 0, want non-zero")
	}
}

func TestRun_CheckMultipleFiles(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("x = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("y = 2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file1, file2}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(multiple files) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_CheckDirectory(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("x = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("y = 2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{dir}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(directory) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_CheckNonexistentFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"/nonexistent/file.star"}, nil, &stdout, &stderr)

	if code == 0 {
		t.Error("RunWithIO(nonexistent file) returned 0, want non-zero")
	}
}

func TestRun_CheckWithLoads(t *testing.T) {
	dir := t.TempDir()

	// Create a library file
	libFile := filepath.Join(dir, "lib.star")
	libContent := `def helper():
    return 42
`
	if err := os.WriteFile(libFile, []byte(libContent), 0644); err != nil {
		t.Fatalf("failed to write lib file: %v", err)
	}

	// Create main file that loads the library
	mainFile := filepath.Join(dir, "main.star")
	mainContent := `load("lib.star", "helper")

result = helper()
`
	if err := os.WriteFile(mainFile, []byte(mainContent), 0644); err != nil {
		t.Fatalf("failed to write main file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{mainFile}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(file with loads) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_TypeErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "types.star")
	if err := os.WriteFile(file, []byte("result = \"hello\" + 42\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	for _, tt := range []struct {
		args []string
		code int
		want string // in the output
	}{
		{nil, exitWarning, "types.star:1:10: warning: operator \"+\" not supported"},
		{[]string{"--format=sarif", "--sarif-root=" + dir}, exitWarning, `"id": "type-error"`},
	} {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(t.Context(), append(tt.args, file), nil, &stdout, &stderr)
		if code != tt.code || !strings.Contains(stdout.String(), tt.want) {
			t.Errorf("%v: exit %d, output %q, %q, want %d, %q", tt.args, code, stdout.String(), stderr.String(), tt.code, tt.want)
		}
	}

	if err := os.WriteFile(file, []byte("result = str(1).pour\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	for _, tt := range []struct {
		args []string
		code int
	}{{nil, exitWarning}, {[]string{"--predeclared=str"}, exitOK}} { // a host can have its own str
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(t.Context(), append(tt.args, file), nil, &stdout, &stderr); code != tt.code {
			t.Errorf("%v: exit %d, output %q, %q, want %d", tt.args, code, stdout.String(), stderr.String(), tt.code)
		}
	}
}

func TestRun_CollectionWrites(t *testing.T) {
	file := filepath.Join(t.TempDir(), "types.star")
	for _, tt := range []struct {
		src  string
		code int
	}{
		{"xs = [1]\nother = xs\nother.append('tea')\nresult = xs[1].upper()\n", exitOK},
		{"d = {'a': 1}\nd['b'] = 'tea'\nresult = d['b'].upper()\n", exitOK},
		{"xs = [1]\nresult = xs[0].upper()\n", exitWarning},
	} {
		if err := os.WriteFile(file, []byte(tt.src), 0644); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := RunWithIO(t.Context(), []string{file}, nil, &stdout, &stderr)
		if code != tt.code || (code == exitWarning && !strings.Contains(stdout.String(), "upper")) {
			t.Errorf("%s: exit %d, want %d, output %q, %q", tt.src, code, tt.code, stdout.String(), stderr.String())
		}
	}
}

func TestExpandPath_HiddenRootAndDot(t *testing.T) {
	dir := t.TempDir()
	hid := filepath.Join(dir, ".hid")
	if err := os.MkdirAll(filepath.Join(hid, ".sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(hid, "a.star"), filepath.Join(hid, ".sub", "b.star"), filepath.Join(dir, "c.star")} {
		if err := os.WriteFile(f, []byte("x = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := expandPath(hid)
	if err != nil || len(got) != 1 {
		t.Errorf("expandPath(hidden root) = %v, %v; want only a.star", got, err)
	}
	t.Chdir(hid)
	for _, root := range []string{".", ".."} {
		got, err := expandPath(root)
		if err != nil || len(got) == 0 {
			t.Errorf("expandPath(%q) = %v, %v; want files", root, got, err)
		}
	}
}

func TestRun_DirectoryExclusion(t *testing.T) {
	root := t.TempDir()
	makeBadFile := func(dir string) string {
		t.Helper()
		path := filepath.Join(root, dir, "x", "zlib.BUILD")
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("def (\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(wantSuccess bool, args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), append([]string{}, args...), nil, &stdout, &stderr)
		if (code == exitOK) != wantSuccess {
			t.Errorf("args %v: exit %d, stdout %s, stderr %s", args, code, stdout.String(), stderr.String())
		}
	}
	nodeModulesFile := makeBadFile("node_modules")
	run(true, root)
	run(false, nodeModulesFile)
	run(false, filepath.Join(root, "node_modules"))
	vendorFile := makeBadFile("vendor")
	run(false, root)
	run(true, "--exclude=vendor", root)
	run(false, "--exclude=vendor", vendorFile)
	run(false, "--exclude=vendor", filepath.Join(root, "vendor"))
	run(true, "--exclude= other, vendor/ ", root)
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--exclude=third_party/vendor", root}, nil, &stdout, &stderr); code != exitError {
		t.Errorf("exit %d for a path, want %d", code, exitError)
	}
	if want := `--exclude takes directory names, not paths: "third_party/vendor"`; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr %q, want %q", stderr.String(), want)
	}
}

func TestRun_LiteralAndRepeatedPaths(t *testing.T) {
	for _, name := range []string{"literal[.star", "test.star"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte("print(missing)\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			if code := RunWithIO(context.Background(), []string{"--json", path, path, dir}, nil, &stdout, &stderr); code != exitError || bytes.Count(stdout.Bytes(), []byte(`"code": "undefined"`)) != 1 {
				t.Errorf("exit %d, want one finding: stdout %s, stderr %s", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestWarningSeverityOverrides(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	file := filepath.Join(dir, "BUILD")
	if err := os.WriteFile(file, []byte("mystery_rule()\n"), 0644); err != nil {
		t.Fatal(err)
	}
	localFile := filepath.Join(dir, "defs.bzl")
	if err := os.WriteFile(localFile, []byte("def f():\n    unused_local = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("sky.toml", []byte("[check]\nwarnings_as_errors = true\n[check.severity]\nunknown_name = 'error'\nunused = 'warning'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json", "sarif"} {
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"-format=" + format, file, localFile}, nil, &out, &stderr)
		if code != exitError {
			t.Errorf("%s: code=%d out=%s stderr=%s", format, code, out.String(), stderr.String())
		}
		if !strings.Contains(out.String(), "unknown-name") || !strings.Contains(out.String(), "unused") {
			t.Errorf("%s missing diagnostics: %s", format, out.String())
		}
		levels := map[string]string{}
		switch format {
		case "text":
			if !strings.Contains(out.String(), "error:") || !strings.Contains(out.String(), "warning:") {
				t.Errorf("text levels: %s", out.String())
			}
		case "json":
			var report struct {
				Diagnostics []struct{ Code, Severity string }
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			for _, d := range report.Diagnostics {
				levels[d.Code] = d.Severity
			}
		case "sarif":
			var report struct {
				Runs []struct {
					Results []struct {
						RuleID string `json:"ruleId"`
						Level  string
					}
				}
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			for _, run := range report.Runs {
				for _, d := range run.Results {
					levels[d.RuleID] = d.Level
				}
			}
		}
		if format != "text" && (levels["unknown-name"] != "error" || levels["unused"] != "warning") {
			t.Errorf("%s levels = %v", format, levels)
		}
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-warnings-as-errors=false", "-severity=unknown-name=warning", file, localFile}, nil, &out, &stderr)
	if code != exitWarning {
		t.Fatalf("override: code=%d out=%s stderr=%s", code, out.String(), stderr.String())
	}
}

func TestWarningsAsErrorsAndExplicitFalse(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	file := filepath.Join(dir, "a.star")
	if err := os.WriteFile(file, []byte("def f():\n    x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want int
	}{{[]string{"-warnings-as-errors"}, exitError}, {[]string{"-warnings-as-errors=false"}, exitWarning}} {
		var out, stderr bytes.Buffer
		args := append(append([]string{}, tc.args...), file)
		if got := RunWithIO(context.Background(), args, nil, &out, &stderr); got != tc.want {
			t.Errorf("%v: got=%d out=%s stderr=%s", args, got, out.String(), stderr.String())
		}
	}
}

func TestCLIWarningPromotionOverridesConfigCodeLevel(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	if err := os.WriteFile("sky.toml", []byte("[check.severity]\nunused = 'warning'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("a.star", []byte("def f():\n    x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"-warnings-as-errors", "a.star"}, exitError},
		{[]string{"-warnings-as-errors", "-severity=unused=warning", "a.star"}, exitWarning},
	} {
		var out, stderr bytes.Buffer
		if got := RunWithIO(context.Background(), tc.args, nil, &out, &stderr); got != tc.want {
			t.Errorf("%v: got=%d out=%s stderr=%s", tc.args, got, out.String(), stderr.String())
		}
	}
}

func TestInvalidConfiguredSeverityOrder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	if err := os.WriteFile("sky.toml", []byte("[check.severity]\nunknown_name = 'bad-first'\nunused = 'bad-second'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		var out, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), []string{"a.star"}, nil, &out, &stderr); code != exitError || !strings.Contains(stderr.String(), `invalid severity for unknown-name: "bad-first"`) {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
	}
}

func TestJSONDiagnosticStructuredRanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.star")
	if err := os.WriteFile(path, []byte("def greet(name):\n    return \"é\" + nam\ny = {\"a\": 1, \"a\": 2}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--format=json", path}, nil, &out, &stderr); code != exitError {
		t.Fatalf("exit %d stderr %q", code, stderr.String())
	}
	var report struct {
		Diagnostics []struct {
			Code      string `json:"code"`
			EndLine   int    `json:"end_line"`
			EndColumn int    `json:"end_column"`
			Related   []struct {
				Line      int    `json:"line"`
				Column    int    `json:"column"`
				EndColumn int    `json:"end_column"`
				Label     string `json:"label"`
			} `json:"related"`
			Suggestions []struct {
				Expected      string `json:"expected"`
				Replacement   string `json:"replacement"`
				Applicability string `json:"applicability"`
			} `json:"suggestions"`
		} `json:"diagnostics"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	var typo, duplicate bool
	for _, d := range report.Diagnostics {
		switch d.Code {
		case "undefined":
			typo = true
			if d.EndLine != 2 || d.EndColumn != 21 || len(d.Suggestions) != 1 || d.Suggestions[0].Expected != "nam" || d.Suggestions[0].Replacement != "name" || d.Suggestions[0].Applicability != "review" {
				t.Errorf("undefined = %+v", d)
			}
		case "duplicate-dict-key":
			duplicate = true
			if d.EndLine != 3 || len(d.Related) != 1 || d.Related[0].Line != 3 || d.Related[0].Label != "first key" {
				t.Errorf("duplicate = %+v", d)
			}
		}
	}
	if !typo || !duplicate {
		t.Fatalf("missing diagnostics: %s", out.String())
	}
}

// Without a file to check, the JSON output is still a report, also if nothing was found
// because of an error.
func TestJSONWithoutFilesIsAReport(t *testing.T) {
	const want = `{"files":0,"errors":0,"warnings":0,"diagnostics":[],"dialects":[]}`

	empty := t.TempDir()
	missing := filepath.Join(empty, "missing.star")
	for _, tc := range []struct {
		name   string
		path   string
		code   int
		stderr string
	}{
		{"empty directory", empty, exitOK, "no files to check"},
		{"missing file", missing, exitError, "missing.star"},
	} {
		for _, flag := range []string{"--json", "--format=json"} {
			t.Run(tc.name+" "+flag, func(t *testing.T) {
				var out, stderr bytes.Buffer
				code := RunWithIO(context.Background(), []string{flag, tc.path}, nil, &out, &stderr)
				if code != tc.code || !strings.Contains(stderr.String(), tc.stderr) {
					t.Errorf("exit %d, stderr %q, want exit %d and %q", code, stderr.String(), tc.code, tc.stderr)
				}

				var got bytes.Buffer
				if err := json.Compact(&got, out.Bytes()); err != nil {
					t.Fatalf("stdout %q: %v", out.String(), err)
				}
				if tc.code == exitError {
					var report jsonOutput
					if err := json.Unmarshal(got.Bytes(), &report); err != nil || !report.Incomplete || len(report.InputErrors) != 1 || report.InputErrors[0].Path != missing || report.Files != 0 || report.Diagnostics == nil || report.Dialects == nil {
						t.Errorf("missing input: %s (%v)", got.String(), err)
					}
				} else if got.String() != want {
					t.Errorf("stdout %s, want %s", got.String(), want)
				}
			})
		}

		t.Run(tc.name+" text", func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{tc.path}, nil, &out, &stderr)
			if code != tc.code || out.Len() != 0 {
				t.Errorf("exit %d, stdout %q, want exit %d and nothing", code, out.String(), tc.code)
			}
		})
	}
}

func TestPartialCheckReportsInputFailures(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG", "")
	for _, tc := range []struct {
		src              string
		errors, warnings int
	}{
		{"x = 1\n", 0, 0},
		{"def f():\n    unused = 1\n", 0, 1},
		{"x = missing_name\n", 1, 0},
	} {
		if err := os.WriteFile("ok.star", []byte(tc.src), 0600); err != nil {
			t.Fatal(err)
		}
		for _, format := range []string{"text", "json", "sarif"} {
			var out, stderr bytes.Buffer
			args := []string{"--format=" + format, "a.star", "ok.star", "b.star"}
			code := RunWithIO(t.Context(), args, nil, &out, &stderr)
			if code != exitError || !strings.Contains(stderr.String(), "a.star") || !strings.Contains(stderr.String(), "b.star") {
				t.Fatalf("%v: exit %d, stderr %q", args, code, stderr.String())
			}
			switch format {
			case "text":
				if !strings.Contains(out.String(), "Incomplete check: 1 file checked, 2 input failures") || strings.Contains(out.String(), "no issues found") {
					t.Errorf("partial text: %q", out.String())
				}
			case "json":
				var report struct {
					Files, Errors, Warnings int
					Incomplete              bool
					Failures                []struct{ Path, Message string } `json:"input_errors"`
				}
				if err := json.Unmarshal(out.Bytes(), &report); err != nil {
					t.Fatal(err)
				}
				if !report.Incomplete || report.Files != 1 || report.Errors != tc.errors || report.Warnings != tc.warnings ||
					len(report.Failures) != 2 || report.Failures[0].Path != "a.star" || report.Failures[1].Path != "b.star" || report.Failures[0].Message == "" {
					t.Errorf("partial JSON: %s", out.String())
				}
			case "sarif":
				if out.Len() != 0 {
					t.Errorf("partial SARIF: %s", out.String())
				}
			}
		}
	}
}

func TestHelpAndInvalidFlagStreams(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--help"}, nil, &out, &stderr); code != exitOK || stderr.Len() != 0 {
		t.Fatalf("help exit=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
	lines := strings.Split(out.String(), "\n")
	if len(lines) < 24 || !strings.Contains(strings.Join(lines[:24], "\n"), "skycheck file.star") {
		t.Errorf("example missing from first 24 lines: %q", out.String())
	}
	for _, line := range lines {
		if len([]rune(line)) > 80 {
			t.Errorf("help line exceeds 80 columns: %q", line)
		}
	}
	out.Reset()
	stderr.Reset()
	if code := RunWithIO(context.Background(), []string{"--formt=json"}, nil, &out, &stderr); code == exitOK || out.Len() != 0 || !strings.Contains(stderr.String(), "--format") || !strings.Contains(stderr.String(), "--help") {
		t.Fatalf("invalid flag exit=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
}
