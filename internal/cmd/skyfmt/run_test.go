package skyfmt

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// expandPath expands a path to a list of files to format.
// If path is a directory, it recursively finds all Starlark files.
func expandPath(path string, excludes ...string) ([]string, error) {
	return expandPathContext(context.Background(), path, filekind.IsStarlarkFile, excludes...)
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

func TestRun_FormatStdin(t *testing.T) {
	input := `def foo():
  return   1
`
	expected := `def foo():
    return 1
`

	stdin := bytes.NewBufferString(input)
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{}, stdin, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(stdin) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	if stdout.String() != expected {
		t.Errorf("RunWithIO(stdin) output = %q, want %q", stdout.String(), expected)
	}
}

func TestRun_FormatFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test.star")
	content := `def foo():
  return   1
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(file) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_FormatFileInPlace(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test.star")
	content := `def foo():
  return   1
`
	expected := `def foo():
    return 1
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-w", file}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-w file) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	// Check file was modified in place
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("failed to read test file: %v", err)
	}
	if string(got) != expected {
		t.Errorf("file content = %q, want %q", string(got), expected)
	}
}

func TestRun_UncheckedOutputPreservesFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "BUILD")
	const input = "x = not {1}\ny=2\n" // go.starlark.net does not read {1}
	if err := os.WriteFile(file, []byte(input), 0644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-w", file}, nil, &stdout, &stderr)
	if code != exitError || stderr.Len() == 0 {
		t.Errorf("RunWithIO(-w file) = %d, stderr = %q; want formatter error", code, stderr.String())
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != input {
		t.Errorf("file content = %q, want original %q", got, input)
	}
}

func TestRun_CheckMode(t *testing.T) {
	dir := t.TempDir()

	// Well-formatted file
	cleanFile := filepath.Join(dir, "clean.star")
	cleanContent := `def foo():
    return 1
`
	if err := os.WriteFile(cleanFile, []byte(cleanContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Poorly-formatted file
	dirtyFile := filepath.Join(dir, "dirty.star")
	dirtyContent := `def foo():
  return   1
`
	if err := os.WriteFile(dirtyFile, []byte(dirtyContent), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	t.Run("clean file", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"-check", cleanFile}, nil, &stdout, &stderr)

		if code != 0 {
			t.Errorf("RunWithIO(-check clean) returned %d, want 0", code)
		}
	})

	t.Run("dirty file", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := RunWithIO(context.Background(), []string{"-check", dirtyFile}, nil, &stdout, &stderr)

		if code == 0 {
			t.Error("RunWithIO(-check dirty) returned 0, want non-zero")
		}
	})
}

func TestRun_DiffMode(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test.star")
	content := `def foo():
  return   1
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-d", file}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-d file) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	// Should output a diff
	if !bytes.Contains(stdout.Bytes(), []byte("-")) && !bytes.Contains(stdout.Bytes(), []byte("+")) {
		t.Error("RunWithIO(-d) did not output a diff")
	}
}

func TestRun_FormatMultipleFiles(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("x=1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("y=2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file1, file2}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(multiple files) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_FormatDirectory(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("x=1\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("y=2\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{dir}, nil, &stdout, &stderr)

	// Should be able to format a directory
	if code != 0 {
		t.Errorf("RunWithIO(directory) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_SyntaxError(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "bad.star")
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
		code := RunWithIO(context.Background(), append([]string{"--check"}, args...), nil, &stdout, &stderr)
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

func TestRun_CompareDirectoryExclusion(t *testing.T) {
	root := t.TempDir()
	vendor := filepath.Join(root, "vendor")
	if err := os.MkdirAll(vendor, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vendor, "BUILD"), []byte("def (\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"--engine=compare", "--exclude=vendor", root}, nil, &stdout, &stderr); code != exitOK {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}

func TestRun_StdinFlagValidation(t *testing.T) {
	for _, args := range [][]string{{"-type=bogus"}, {"-w"}, {"-engine=COMPARE", "-w"}} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), args, bytes.NewBufferString("x = 1\n"), &stdout, &stderr); code != exitError || stdout.Len() != 0 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestRun_SingleFilePrintsRawOutput(t *testing.T) {
	for _, content := range []string{"x = 1\n", "x=1\n"} {
		file := filepath.Join(t.TempDir(), "test.star")
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr); code != exitOK || stdout.String() != "x = 1\n" {
			t.Errorf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
		}
	}
}

func TestRun_CheckDiff(t *testing.T) {
	content := "x=1\n"
	file := filepath.Join(t.TempDir(), "test.star")
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{nil, {file}} {
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), append([]string{"-check", "-d"}, paths...), bytes.NewBufferString(content), &stdout, &stderr); code != exitNeedsFormat || !bytes.Contains(stdout.Bytes(), []byte("+x = 1")) {
			t.Errorf("paths %v: exit %d, stdout %q, stderr %q", paths, code, stdout.String(), stderr.String())
		}
	}
}

func TestRun_CSTDoesNotWriteBrokenSource(t *testing.T) {
	file := filepath.Join(t.TempDir(), "broken.star")
	source := []byte("x= [1, 2\n")
	if err := os.WriteFile(file, source, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"-engine=cst", "-w", file}, nil, &stdout, &stderr); code != exitError || !strings.Contains(stderr.String(), "syntax error") {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
	got, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(got, source) {
		t.Fatalf("source changed: %q, %v", got, err)
	}
}

func TestDiffOverlappingPathsProducesOnePatch(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.star")
	if err := os.WriteFile(path, []byte("x=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-d", root, path}, nil, &out, &stderr)
	if code != exitOK || strings.Count(out.String(), "--- ") != 1 {
		t.Fatalf("exit=%d diff=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestUniquePathsKeepsFirstSpelling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.star")
	alias := filepath.Dir(path) + string(os.PathSeparator) + "." + string(os.PathSeparator) + "a.star"
	got := uniquePaths([]string{path, alias, path})
	if len(got) != 1 || got[0] != path {
		t.Fatalf("got %v", got)
	}
}

func TestExplicitBuildSuffixUsesBuildFormatting(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "BUILD.zlib")
	if err := os.WriteFile(path, []byte("cc_library(name=\"z\",srcs=[\"b.c\",\"a.c\"])\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{path}, nil, &out, &stderr)
	if code != exitOK || !strings.Contains(out.String(), "cc_library(\n") || !strings.Contains(out.String(), "a.c") || !strings.Contains(out.String(), "b.c") || strings.Index(out.String(), "a.c") > strings.Index(out.String(), "b.c") {
		t.Fatalf("exit=%d output=%q stderr=%q", code, out.String(), stderr.String())
	}
	files, err := expandPath(root)
	if err != nil || len(files) != 0 {
		t.Fatalf("discovery=%v err=%v", files, err)
	}
}

func TestUniquePathsWindowsCaseAlias(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path semantics")
	}
	path := filepath.Join(t.TempDir(), "a.star")
	if err := os.WriteFile(path, []byte("x=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(filepath.Dir(path), "A.STAR")
	first, firstErr := os.Stat(path)
	second, secondErr := os.Stat(alias)
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	if secondErr != nil || !os.SameFile(first, second) {
		t.Skip("temporary directory does not resolve case aliases")
	}
	got := uniquePaths([]string{path, alias})
	if len(got) != 1 {
		t.Fatalf("case aliases not deduplicated: %v", got)
	}
}
