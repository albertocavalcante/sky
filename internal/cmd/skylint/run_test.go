package skylint

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/cli/diagnostic"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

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

func TestRun_NoArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{}, nil, &stdout, &stderr)

	// Should show usage or error when no files provided
	if code == 0 && stdout.Len() == 0 && stderr.Len() == 0 {
		t.Error("RunWithIO() with no args produced no output")
	}
}

func TestRun_LintCleanFile(t *testing.T) {
	// Create a temporary clean Starlark file
	dir := t.TempDir()
	file := filepath.Join(dir, "clean.star")
	content := `"""A clean module."""

def greet(name):
    """Greet someone by name."""
    return "Hello, " + name
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(clean file) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_LintFileWithIssues(t *testing.T) {
	// Create a temporary file with lint issues
	dir := t.TempDir()
	file := filepath.Join(dir, "issues.star")
	content := `def BadName():  # function name should be snake_case
    x = 1  # unused variable
    return None
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	// Should return non-zero for files with issues
	if code == 0 {
		t.Error("RunWithIO(file with issues) returned 0, want non-zero")
	}
}

func TestRun_LintMultipleFiles(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("\"\"\"Module a.\"\"\"\n\nx = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("\"\"\"Module b.\"\"\"\n\ny = 2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file1, file2}, nil, &stdout, &stderr)

	// Should process multiple files
	if code != 0 {
		t.Errorf("RunWithIO(multiple files) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_LintNonexistentFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"/nonexistent/file.star"}, nil, &stdout, &stderr)

	if code == 0 {
		t.Error("RunWithIO(nonexistent file) returned 0, want non-zero")
	}
}

func TestRun_LintDirectory(t *testing.T) {
	dir := t.TempDir()

	// Create some .star files in the directory
	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("\"\"\"Module a.\"\"\"\n\nx = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("\"\"\"Module b.\"\"\"\n\ny = 2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{dir}, nil, &stdout, &stderr)

	// Should be able to lint a directory
	if code != 0 {
		t.Errorf("RunWithIO(directory) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_OutputFormats(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test.star")
	if err := os.WriteFile(file, []byte("\"\"\"Test module.\"\"\"\n\nx = 1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	formats := []string{"text", "json", "github"}
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{"-format", format, file}, nil, &stdout, &stderr)

			if code != 0 {
				t.Errorf("RunWithIO(-format %s) returned %d, want 0\nstderr: %s", format, code, stderr.String())
			}
		})
	}
}

const fixableSrc = "load(\"//a:b.bzl\", \"x\")\n\ndef f(a):\n    return 1\n"

func TestRun_FixExitReflectsRemainingFindings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(file, []byte(fixableSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--fix", "--format", "json", file}, nil, &stdout, &stderr)
	if code != exitWarning {
		t.Errorf("--fix with remaining warnings: code = %d, want %d\nstderr: %s", code, exitWarning, stderr.String())
	}
	var parsed any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Errorf("--format json ignored in fix mode: %v\n%s", err, stdout.String())
	}
	b, _ := os.ReadFile(file)
	if strings.Contains(string(b), "load(") {
		t.Errorf("unused load was not fixed: %s", b)
	}
}

// The fixes of two rules for one statement used to join two of its lines, which
// put the assignment into the comment.
func TestRun_FixKeepsStatementBehindComment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.bzl")
	const src = "def m():  # Skylark macro\n\n    v2 = PACKAGE_NAME\n    return v2\n"
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"-fix", file}, nil, &stdout, &stderr); code == exitError {
		t.Fatalf("code = %d\nstderr: %s", code, stderr.String())
	}
	const want = "def m():  # Starlark macro\n    v2 = native.package_name()\n    return v2\n"
	if b, _ := os.ReadFile(file); string(b) != want {
		t.Errorf("fixed =\n%s\nwant\n%s", b, want)
	}
}

func TestRun_FixDiffDoesNotWrite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(file, []byte(fixableSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--fix", "--diff", file}, nil, &stdout, &stderr)
	if code != exitWarning {
		t.Errorf("code = %d, want %d", code, exitWarning)
	}
	if b, _ := os.ReadFile(file); string(b) != fixableSrc {
		t.Errorf("--diff modified file: %s", b)
	}
}

func TestRun_FlagValidation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(file, []byte(fixableSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--format", "bogus", file},
		{"--fix", "--format", "bogus", file},
		{"--diff", file},
	} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), args, nil, &stdout, &stderr); code != exitError {
			t.Errorf("%v: code = %d, want %d", args, code, exitError)
		}
	}
	if b, _ := os.ReadFile(file); string(b) != fixableSrc {
		t.Errorf("file modified by invalid invocation: %s", b)
	}
}

func TestRun_GitHubFormatEscapesWorkflowCommands(t *testing.T) {
	dir := t.TempDir()
	name := "a\n::stop-commands::TOKEN\n.bzl"
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, []byte("def f(:\n"), 0o644); err != nil {
		t.Skipf("cannot create file with newline in name: %v", err)
	}
	for _, args := range [][]string{{"--format", "github", file}, {"--fix", "--format", "github", file}} {
		var stdout, stderr bytes.Buffer
		RunWithIO(context.Background(), args, nil, &stdout, &stderr)
		for _, line := range strings.Split(stdout.String(), "\n") {
			if strings.HasPrefix(line, "::stop-commands") {
				t.Errorf("args %v: workflow command injection:\n%q", args, stdout.String())
			}
		}
		if !strings.Contains(stdout.String(), "%0A") {
			t.Errorf("args %v: newline not escaped: %q", args, stdout.String())
		}
	}
}

func TestRun_ConfigSeverityErrorOverride(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.bzl")
	if err := os.WriteFile(file, []byte("print(\"hi\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "c.json")
	if err := os.WriteFile(cfg, []byte(`{"enable":["print"],"disable":["all"],"rules":{"print":{"severity":"error"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--config", cfg, "--enable=print", file}, nil, &stdout, &stderr)
	if code != exitError {
		t.Errorf("exit = %d, want %d (error severity)\nstdout: %s", code, exitError, stdout.String())
	}
	if !strings.Contains(stdout.String(), "error:") {
		t.Errorf("output lacks an error finding: %s", stdout.String())
	}
}

func TestRun_ConfigUnknownSeverityFails(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.bzl")
	if err := os.WriteFile(file, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "c.json")
	if err := os.WriteFile(cfg, []byte(`{"rules":{"print":{"severity":"fatal"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--config", cfg, file}, nil, &stdout, &stderr)
	if code != exitError || !strings.Contains(stderr.String(), "fatal") {
		t.Errorf("exit = %d, stderr = %q; want exit %d naming the severity", code, stderr.String(), exitError)
	}
}

func TestRun_EllipsisPattern(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "pkg", "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	src := []byte("print(\"hi\")\n")
	for _, p := range []string{filepath.Join(root, "top.bzl"), filepath.Join(sub, "deep.bzl")} {
		if err := os.WriteFile(p, src, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	for _, arg := range []string{"./...", "...", "pkg/...", "./pkg/...", filepath.Join(root, "pkg") + "/..."} {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"--format=compact", arg}, nil, &stdout, &stderr)
		if code != exitWarning {
			t.Errorf("%s: exit = %d, want %d\nstderr: %s", arg, code, exitWarning, stderr.String())
		}
		wantTop := arg == "./..." || arg == "..."
		if got := strings.Contains(stdout.String(), "top.bzl"); got != wantTop {
			t.Errorf("%s: top.bzl linted = %v, want %v", arg, got, wantTop)
		}
		if !strings.Contains(stdout.String(), "deep.bzl") {
			t.Errorf("%s: deep.bzl not linted: %s", arg, stdout.String())
		}
	}
}

func TestRun_UnknownRuleNamesInFlags(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(file, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, flagName := range []string{"--enable", "--disable"} {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{flagName + "=print,bogus-one,bogus-two", file}, nil, &stdout, &stderr)
		if code != exitError {
			t.Errorf("%s: exit = %d, want %d", flagName, code, exitError)
		}
		if !strings.Contains(stderr.String(), "bogus-one") || !strings.Contains(stderr.String(), "bogus-two") {
			t.Errorf("%s: stderr does not list the unknown names: %q", flagName, stderr.String())
		}
		if strings.Contains(stderr.String(), "print") {
			t.Errorf("%s: known rule reported as unknown: %q", flagName, stderr.String())
		}
	}
	// Categories, "all" and globs still work.
	for _, v := range []string{"all", "correctness", "native-*"} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), []string{"--disable=" + v, file}, nil, &stdout, &stderr); code == exitError {
			t.Errorf("--disable=%s: exit = %d, stderr %q", v, code, stderr.String())
		}
	}
}

func TestRun_EllipsisOnFileIsAnError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(file, []byte("print(\"hi\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file + "/..."}, nil, &stdout, &stderr)
	if code != exitError || !strings.Contains(stderr.String(), "not a directory") {
		t.Errorf("exit = %d, stderr = %q; want exit %d with \"not a directory\"", code, stderr.String(), exitError)
	}
	if strings.Contains(stdout.String(), "print") {
		t.Errorf("the file was linted: %s", stdout.String())
	}
}

func TestRun_UnknownRuleErrorPointsToListRules(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.bzl")
	if err := os.WriteFile(file, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(cfg, []byte(`{"disable":["stale-rule"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--enable=bogus", file},
		{"--disable=bogus", file},
		{"--config", cfg, file},
	} {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), args, nil, &stdout, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), "skylint --list-rules") {
			t.Errorf("%v: exit = %d, stderr = %q", args, code, stderr.String())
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

func TestRun_ExplicitSymlinkDirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "node_modules")
	if err := os.MkdirAll(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "BUILD"), []byte("def (\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "node_modules-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{link}, nil, &stdout, &stderr); code == exitOK {
		t.Errorf("explicitly named directory link skipped: stdout %s, stderr %s", stdout.String(), stderr.String())
	}
}

func TestWarningsAsErrorsExplicitFalseOverridesConfig(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.bzl")
	config := filepath.Join(dir, ".skylint.json")
	if err := os.WriteFile(file, []byte(fixableSrc), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"warnings_as_errors":true}`), 0644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if got := RunWithIO(context.Background(), []string{"-config", config, "-warnings-as-errors=false", file}, nil, &stdout, &stderr); got != exitWarning {
		t.Fatalf("exit=%d stdout=%s stderr=%s", got, stdout.String(), stderr.String())
	}
}

func TestProjectLintConfigFallbackAndJSONPrecedence(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	dir := t.TempDir()
	project := filepath.Join(dir, "sky.toml")
	if err := os.WriteFile(project, []byte("[lint]\ndisable = ['module-docstring']\nwarnings_as_errors = true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, source, _, err := loadLintConfig("", dir)
	if err != nil || source.Path != project || !cfg.WarningsAsErrors || len(cfg.Disable) != 1 {
		t.Fatalf("cfg=%+v source=%v err=%v", cfg, source, err)
	}
	legacy := filepath.Join(dir, ".skylint.json")
	if err := os.WriteFile(legacy, []byte(`{"warnings_as_errors":false}`), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, source, _, err = loadLintConfig("", dir)
	if err != nil || source.Path != legacy || cfg.WarningsAsErrors {
		t.Fatalf("cfg=%+v source=%v err=%v", cfg, source, err)
	}
}

func TestUnifiedStarlarkLintConfigAndUnknownRule(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	config := filepath.Join(dir, "config.sky")
	file := filepath.Join(dir, "a.star")
	if err := os.WriteFile(config, []byte("def configure():\n    return {'lint': {'disable': ['not-a-real-rule-xyz']}}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{file}, nil, &out, &stderr); code != exitError || !strings.Contains(stderr.String(), "not-a-real-rule-xyz") {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
}

func TestExplicitLintJSONOverridesUnifiedConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SKY_CONFIG", "")
	project := filepath.Join(dir, "sky.toml")
	legacy := filepath.Join(dir, "custom.json")
	if err := os.WriteFile(project, []byte("[lint]\nwarnings_as_errors = true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte(`{"warnings_as_errors":false}`), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, source, _, err := loadLintConfig(legacy, dir)
	if err != nil || source.Path != legacy || cfg.WarningsAsErrors {
		t.Fatalf("cfg=%+v source=%v err=%v", cfg, source, err)
	}
}

func TestUnifiedTOMLRuleEffectsAndJSONNotice(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	if err := os.WriteFile("sky.toml", []byte("[lint]\nenable = ['print']\nwarnings_as_errors = true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("a.bzl", []byte("print('hi')\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"a.bzl"}, nil, &out, &stderr); code != exitError || !strings.Contains(out.String(), "print") {
		t.Fatalf("TOML: code=%d output=%s stderr=%s", code, out.String(), stderr.String())
	}
	if err := os.WriteFile(".skylint.json", []byte(`{"enable":["print"],"warnings_as_errors":false}`), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := RunWithIO(context.Background(), []string{"a.bzl"}, nil, &out, &stderr); code != exitWarning || strings.Count(stderr.String(), "unified lint config is ignored") != 1 {
		t.Fatalf("JSON precedence: code=%d output=%s stderr=%s", code, out.String(), stderr.String())
	}
}

func TestUnifiedLintConfigRejectsUnknownKey(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SKY_CONFIG", "")
	if err := os.WriteFile("sky.toml", []byte("[lint]\nwarning_as_errors = true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("a.bzl", []byte("x = 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"a.bzl"}, nil, &out, &stderr); code != exitError || !strings.Contains(stderr.String(), "lint.warning_as_errors") {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
}

func TestRunFixConvergesAndDiffDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "defs.bzl")
	src := "X = attr.label_list(non_empty = True, single_file = True, cfg = \"host\")\n"
	if err := os.WriteFile(path, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), append(args, path), nil, &stdout, &stderr)
		if code == exitError {
			t.Fatalf("%v: %s", args, stderr.String())
		}
		return stdout.String()
	}
	diff := run("--fix", "--diff", "--enable=all")
	if rich := run("--fix", "--diff", "--enable=all", "--format=rich", "--color=always", "--hyperlinks"); rich != diff {
		t.Errorf("rich mode changed the patch: %q, want %q", rich, diff)
	}
	if !strings.Contains(diff, "allow_empty") || !strings.Contains(diff, "allow_single_file") || !strings.Contains(diff, "cfg = \"exec\"") {
		t.Errorf("diff misses later-pass fixes: %s", diff)
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Fatal("diff mode modified file")
	}
	run("--fix", "--enable=all")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	run("--fix", "--enable=all")
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Errorf("second fix changed file:\n%s\n%s", first, second)
	}
}

func TestRunFixManyOverlappingNativeLoads(t *testing.T) {
	dir := t.TempDir()
	// Native load fixes need a workspace root to resolve repository names.
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(dir, "a.bzl"), filepath.Join(dir, "b.bzl")
	var src strings.Builder
	src.WriteString("\"\"\"D.\"\"\"\n")
	names := []string{"cc_library", "cc_binary", "cc_test", "cc_import", "java_library", "java_binary", "java_test", "java_import", "sh_binary", "sh_library", "sh_test"}
	for _, name := range names {
		_, err := fmt.Fprintf(&src, "\ndef my_%s(name):\n    \"\"\"M.\n\n    Args:\n      name: n.\n    \"\"\"\n    native.%s(name = name)\n", name, name)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(a, []byte(src.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("\"\"\"D.\"\"\"\nX = PACKAGE_NAME\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--fix", dir}, nil, &out, &stderr)
	actual, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	if code == exitError || strings.Contains(string(actual), "native.") || strings.Contains(stderr.String(), "skipped due to conflicts") {
		t.Fatalf("code=%d stderr=%s content=%s", code, &stderr, actual)
	}
	for _, name := range names {
		if !strings.Contains(string(actual), `"`+name+`"`) || !strings.Contains(string(actual), name+"(name = name)") {
			t.Errorf("missing load or retained call for %s: %s", name, actual)
		}
	}
	second, err := os.ReadFile(b)
	if err != nil || !strings.Contains(string(second), "X = native.package_name()") {
		t.Fatalf("other file not fixed: %s, %v", second, err)
	}
}

// Without a discoverable or in-cwd workspace, do not guess an external
// repository mapping for a native fix.
func TestNativeFixWithoutWorkspaceIsWithheld(t *testing.T) {
	base := t.TempDir()
	cwd, sourceDir := filepath.Join(base, "cwd"), filepath.Join(base, "outside")
	for _, dir := range []string{cwd, sourceDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(cwd)
	path := filepath.Join(sourceDir, "defs.bzl")
	src := []byte("def macro(name):\n    native.cc_library(name = name)\n")
	if err := os.WriteFile(path, src, 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--disable=all", "--enable=native-cc-library", "--fix", path}, nil, &out, &stderr)
	if code != exitWarning || !strings.Contains(out.String(), "native-cc-library") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, src) {
		t.Fatalf("source=%q err=%v", got, err)
	}
}

func TestRichLintUsesCapturedSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "example.bzl")
	src := "def greet(name):\n    print(name)\n"
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=rich", "--color=never", path}, nil, &out, &stderr)
	if code != exitWarning {
		t.Fatalf("exit %d stderr %q", code, stderr.String())
	}
	if !strings.Contains(out.String(), "warning[") || !strings.Contains(out.String(), "print(name)") || strings.Contains(out.String(), "\x1b") {
		t.Fatalf("rich output = %q", out.String())
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != src {
		t.Fatalf("source changed: %q %v", data, err)
	}
}

func TestRichLintHighlightsSource(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("demo.bzl", []byte("def greet(name):\n    print(\"Hi\", name)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(t.Context(), []string{"--format=rich", "--color=always", "demo.bzl"}, nil, &out, &stderr)
	if code != exitWarning || !strings.Contains(out.String(), "\x1b[35mdef\x1b[0m") || !strings.Contains(out.String(), "\x1b[32m\"Hi\"\x1b[0m") {
		t.Fatalf("exit %d, report %q, stderr %q", code, out.String(), stderr.String())
	}
}

func TestRichReporterFailuresAndHints(t *testing.T) {
	r := richReporter{options: diagnostic.Options{Color: "never"}}
	var out bytes.Buffer
	result := &linter.Result{Files: 1, Errors: []linter.FileError{{Path: "bad\x1bpath", Err: fmt.Errorf("read\nfailed")}}}
	if err := r.Report(&out, result); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "no issues found") || strings.Contains(out.String(), "\x1b") || !strings.Contains(out.String(), "read failed") || !strings.Contains(out.String(), "Incomplete lint") {
		t.Fatalf("file error = %q", out.String())
	}
	out.Reset()
	result = &linter.Result{Files: 1, Findings: []linter.Finding{{FilePath: "x", Line: 1, Column: 1, EndLine: 1, EndColumn: 2, Rule: "rule", Message: "message", Severity: linter.SeverityInfo, Replacement: &linter.Replacement{Start: 0, End: 1, Content: "y"}}}, Sources: map[string][]byte{"x": []byte("x\n")}}
	if err := r.Report(&out, result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "--fix --diff") || strings.Contains(out.String(), "no issues found") {
		t.Fatalf("finding = %q", out.String())
	}
	result.Findings[0].FixWithheld = true
	out.Reset()
	if err := r.Report(&out, result); err != nil || strings.Contains(out.String(), "--fix --diff") {
		t.Fatalf("withheld fix: %q %v", out.String(), err)
	}
	result.Findings[0].FixWithheld = false
	result.Findings[0].Replacement = nil
	out.Reset()
	if err := r.Report(&out, result); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "--fix --diff") {
		t.Fatalf("unexpected fix hint: %q", out.String())
	}
	if err := r.Report(failingWriter{}, result); err == nil {
		t.Fatal("missing writer error")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("write failed") }

func TestRichDialectWarning(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("requires control characters in filenames")
	}
	t.Chdir(t.TempDir())
	t.Setenv("SKY_CONFIG", "")
	for path, contents := range map[string]string{"d\x1b[31m.pyi": "dialect(name = \"d\", files = [\"MODULE.bazel\"])\nclass Env: ...", "a.star": "x = 1\n"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out, stderr bytes.Buffer
	RunWithIO(t.Context(), []string{"--format=rich", "--dialect=./d\x1b[31m.pyi", "a.star"}, nil, &out, &stderr)
	if !strings.Contains(stderr.String(), "warning:") || strings.ContainsAny(stderr.String(), "\x1b\r") {
		t.Fatalf("unsafe or missing dialect warning: %q", stderr.String())
	}
}

func TestRichLintKeepsReportsPlain(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("example.bzl", []byte("def greet(name):\n    print(name)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"compact", "text", "json", "github", "sarif"} {
		var out, stderr bytes.Buffer
		code := RunWithIO(t.Context(), []string{"--format=" + format, "--color=always", "--hyperlinks", "example.bzl"}, nil, &out, &stderr)
		if code != exitWarning || out.Len() == 0 || strings.Contains(out.String(), "\x1b") {
			t.Errorf("%s: exit %d, report %q, stderr %q", format, code, out.String(), stderr.String())
		}
		if (format == "json" || format == "sarif") && !json.Valid(out.Bytes()) {
			t.Errorf("%s: invalid JSON %q", format, out.String())
		}
	}
}
