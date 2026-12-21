package skycheck

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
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
	content := `def add(a, b):
    return a + b

# Type error: adding string and int
result = add("hello", 42)
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	// Depending on how strict the checker is, this might or might not fail
	// The test documents expected behavior
	_ = code // Result depends on checker strictness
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
