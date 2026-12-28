package skycheck

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDirectoryDiscoversBazelNamingVariants guards bug 9 of #168: directory
// walks skipped *.BUILD, *.MODULE.bazel and WORKSPACE.bzlmod, so a gate over
// "." passed without looking at them.
func TestDirectoryDiscoversBazelNamingVariants(t *testing.T) {
	dir := t.TempDir()
	bad := "x = (\n" // syntax error
	for _, name := range []string{"zlib.BUILD", "deps.MODULE.bazel", "WORKSPACE.bzlmod"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Not Starlark: must never be discovered, whatever it contains.
	if err := os.WriteFile(filepath.Join(dir, "README.BUILD.md"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{dir}, nil, &stdout, &stderr)
	out := stdout.String() + stderr.String()

	if code == 0 {
		t.Errorf("exit code = 0, want non-zero\n%s", out)
	}
	for _, name := range []string{"zlib.BUILD", "deps.MODULE.bazel", "WORKSPACE.bzlmod"} {
		if !strings.Contains(out, name) {
			t.Errorf("output does not mention %s:\n%s", name, out)
		}
	}
	if strings.Contains(out, "README.BUILD.md") {
		t.Errorf("README.BUILD.md must not be discovered:\n%s", out)
	}
}

func TestDirectorySkipsTemplateFiles(t *testing.T) {
	dir := t.TempDir()
	// Invalid Starlark / template placeholder syntax that would fail if discovered.
	tmplSrc := "VALUE = {{VALUE}}\n"
	templates := []string{
		"value.tmpl.bzl",
		"empty.template.bzl",
		"defs.bzl.tpl",
		"config.tmpl.star",
		"config.template.star",
		"BUILD.tmpl",
		"BUILD.template",
		"BUILD.tpl",
	}
	for _, name := range templates {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(tmplSrc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Real Starlark files must still be discovered.
	for name, content := range map[string]string{
		"defs.bzl":     "X = 1\n",
		"BUILD.bazel":  "exports_files([\"defs.bzl\"])\n",
		"template.bzl": "Y = 2\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{dir}, nil, &stdout, &stderr)
	out := stdout.String() + stderr.String()
	if code != 0 {
		t.Fatalf("recursive discovery exit code = %d, want 0 (templates must be skipped):\n%s", code, out)
	}
	for _, name := range templates {
		if strings.Contains(out, name) {
			t.Errorf("recursive discovery output unexpectedly mentions template %s:\n%s", name, out)
		}
	}

	// Explicit CLI paths to template files must still be checked.
	for _, name := range []string{"value.tmpl.bzl", "empty.template.bzl"} {
		stdout.Reset()
		stderr.Reset()
		explicit := filepath.Join(dir, name)
		code = RunWithIO(context.Background(), []string{explicit}, nil, &stdout, &stderr)
		out = stdout.String() + stderr.String()
		if code == 0 || !strings.Contains(out, name) {
			t.Errorf("explicit %s: exit=%d, want non-zero mentioning %s:\n%s", name, code, name, out)
		}
	}

	// Prove real Starlark files are actually discovered alongside skipped templates.
	for _, name := range []string{"defs.bzl", "BUILD.bazel", "template.bzl"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x = (\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stdout.Reset()
	stderr.Reset()
	code = RunWithIO(context.Background(), []string{dir}, nil, &stdout, &stderr)
	out = stdout.String() + stderr.String()
	if code == 0 {
		t.Fatalf("recursive discovery with broken real files exited 0:\n%s", out)
	}
	for _, name := range []string{"defs.bzl", "BUILD.bazel", "template.bzl"} {
		if !strings.Contains(out, name) {
			t.Errorf("recursive discovery failed to check %s:\n%s", name, out)
		}
	}
	for _, name := range templates {
		if strings.Contains(out, name) {
			t.Errorf("recursive discovery output unexpectedly mentions template %s:\n%s", name, out)
		}
	}
}
