package skydoc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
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

func TestOutputWritesThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "output")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := writeFileAtomic(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v, %v", info, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Fatalf("target = %q, %v", got, err)
	}
}

func TestUTF8BOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "defs.bzl")
	if err := os.WriteFile(path, []byte("\xef\xbb\xbfdef f():\n    \"\"\"Doc \ufeff marker.\"\"\"\n    pass\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{path}, nil, &out, &stderr); code != 0 || !strings.Contains(out.String(), "\ufeff") {
		t.Fatalf("exit %d, output %q, stderr %q", code, out.String(), stderr.String())
	}
}

func TestRun_Help(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-help"}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-help) returned %d, want 0", code)
	}
}

func TestRun_GenerateDocForFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "lib.star")
	content := `"""A sample library for testing.

This library provides utility functions.
"""

def greet(name):
    """Greet someone by name.

    Args:
        name: The name of the person to greet.

    Returns:
        A greeting string.
    """
    return "Hello, " + name

def add(a, b):
    """Add two numbers.

    Args:
        a: First number.
        b: Second number.

    Returns:
        The sum of a and b.
    """
    return a + b

# A constant
DEFAULT_GREETING = "Hello"
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(file) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	output := stdout.String()

	// Check that functions are documented
	if !strings.Contains(output, "greet") {
		t.Error("output does not contain 'greet' function")
	}
	if !strings.Contains(output, "add") {
		t.Error("output does not contain 'add' function")
	}
}

func TestRun_OutputFormats(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "lib.star")
	content := `def foo():
    """A simple function."""
    pass
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	formats := []struct {
		name  string
		flag  string
		check string
	}{
		{"markdown", "md", "#"},
		{"json", "json", "{"},
	}

	for _, tc := range formats {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := RunWithIO(context.Background(), []string{"-format", tc.flag, file}, nil, &stdout, &stderr)

			if code != 0 {
				t.Errorf("RunWithIO(-format %s) returned %d, want 0\nstderr: %s", tc.flag, code, stderr.String())
			}

			if !strings.Contains(stdout.String(), tc.check) {
				t.Errorf("output for format %s does not contain expected %q", tc.flag, tc.check)
			}
		})
	}
}

func TestRun_OutputToFile(t *testing.T) {
	dir := t.TempDir()
	inputFile := filepath.Join(dir, "lib.star")
	outputFile := filepath.Join(dir, "lib.md")

	content := `def foo():
    """A function."""
    pass
`
	if err := os.WriteFile(inputFile, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-o", outputFile, inputFile}, nil, &stdout, &stderr)

	if code != 0 {
		t.Errorf("RunWithIO(-o file) returned %d, want 0\nstderr: %s", code, stderr.String())
	}

	// Check output file was created
	if _, err := os.Stat(outputFile); os.IsNotExist(err) {
		t.Error("output file was not created")
	}
}

func TestRun_NoDocstrings(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "nodocs.star")
	content := `def foo():
    pass

def bar():
    pass
`
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file}, nil, &stdout, &stderr)

	// Should still work, just with minimal docs
	if code != 0 {
		t.Errorf("RunWithIO(file without docstrings) returned %d, want 0\nstderr: %s", code, stderr.String())
	}
}

func TestRun_MultipleFiles_NotSupported(t *testing.T) {
	dir := t.TempDir()

	file1 := filepath.Join(dir, "a.star")
	file2 := filepath.Join(dir, "b.star")

	if err := os.WriteFile(file1, []byte("def foo():\n    pass\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	if err := os.WriteFile(file2, []byte("def bar():\n    pass\n"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{file1, file2}, nil, &stdout, &stderr)

	// Multiple files are not supported - skydoc expects exactly one file
	if code == 0 {
		t.Error("RunWithIO(multiple files) returned 0, want non-zero (multiple files not supported)")
	}
	if !strings.Contains(stderr.String(), "expected exactly one file") {
		t.Errorf("expected error about one file, got: %s", stderr.String())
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

func TestRun_NonexistentFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"/nonexistent/file.star"}, nil, &stdout, &stderr)

	if code == 0 {
		t.Error("RunWithIO(nonexistent file) returned 0, want non-zero")
	}
}

func TestRun_BadFormatKeepsExistingOutput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "lib.star")
	if err := os.WriteFile(src, []byte("def f():\n    \"\"\"Doc.\"\"\"\n    pass\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.md")
	if err := os.WriteFile(out, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-format", "nope", "-o", out, src}, nil, &stdout, &stderr)
	if code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
	if b, _ := os.ReadFile(out); string(b) != "precious" {
		t.Errorf("existing output clobbered: %q", b)
	}
	// Successful run replaces the file and leaves no temp files.
	stdout.Reset()
	stderr.Reset()
	if code := RunWithIO(context.Background(), []string{"-o", out, src}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("code = %d: %s", code, stderr.String())
	}
	if b, _ := os.ReadFile(out); string(b) == "precious" {
		t.Error("output not replaced")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("unexpected leftover files: %v", entries)
	}
}

// #416: the JSON output keeps Args free text and writes empty lists as [].
func TestJSONFreeTextAndEmptyGlobals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.bzl")
	src := "def f(a):\n    \"\"\"Sum.\n\n    Args:\n      See the guide for details.\n      a: first\n    \"\"\"\n    pass\n"
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), []string{"-format", "json", path}, nil, &out, &stderr); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	got := out.String()
	for _, want := range []string{`"ArgsText": "See the guide for details."`, `"Globals": []`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "null") {
		t.Errorf("null in %s", got)
	}
}

func TestOutputProtectsInput(t *testing.T) {
	const src = "def f():\n    \"\"\"Doc.\"\"\"\n    pass\n"
	for _, kind := range []string{"same", "relative", "missing parent", "symlink", "hardlink", "existing docs"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "lib.star")
			output := filepath.Join(dir, "out.md")
			if err := os.WriteFile(input, []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "same":
				output = input
			case "relative":
				t.Chdir(dir)
				input, output = "lib.star", "./lib.star"
			case "missing parent":
				t.Chdir(dir)
				input, output = "lib.star", filepath.FromSlash("missing/../lib.star")
			case "symlink":
				if err := os.Symlink(input, output); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "hardlink":
				if err := os.Link(input, output); err != nil {
					t.Skipf("hard link unavailable: %v", err)
				}
			case "existing docs":
				if err := os.WriteFile(output, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			}

			var stdout, stderr bytes.Buffer
			code := RunWithIO(t.Context(), []string{"-o", output, input}, nil, &stdout, &stderr)
			if got, err := os.ReadFile(input); err != nil || string(got) != src {
				t.Errorf("input changed: %q, %v", got, err)
			}
			if kind == "existing docs" {
				got, err := os.ReadFile(output)
				if code != 0 || err != nil || !strings.Contains(string(got), "Doc.") {
					t.Fatalf("exit %d, docs %q, error %v, stderr %q", code, got, err, stderr.String())
				}
				return
			}
			if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "different output file") {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
			if got, err := os.ReadFile(filepath.Clean(output)); err != nil || string(got) != src {
				t.Errorf("output alias changed: %q, %v", got, err)
			}
		})
	}
}
