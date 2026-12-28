package skyfmt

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
	bad := "x   =   1\n" // valid but unformatted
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
	code := RunWithIO(context.Background(), []string{"-check", dir}, nil, &stdout, &stderr)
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
	// Unformatted valid Starlark inside templates so -check proves whether they were visited.
	unformatted := "x   =   1\n"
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
		if err := os.WriteFile(filepath.Join(dir, name), []byte(unformatted), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Already-formatted real Starlark files must be discovered cleanly.
	for name, content := range map[string]string{
		"defs.bzl":    "x = 1\n",
		"BUILD.bazel": "exports_files([\"defs.bzl\"])\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-check", dir}, nil, &stdout, &stderr)
	out := stdout.String() + stderr.String()
	if code != 0 {
		t.Fatalf("recursive discovery exit code = %d, want 0 (templates must be skipped):\n%s", code, out)
	}
	for _, name := range templates {
		if strings.Contains(out, name) {
			t.Errorf("recursive discovery output unexpectedly mentions template %s:\n%s", name, out)
		}
	}

	// Explicit CLI paths to template files must still be formatted/checked.
	for _, name := range []string{"value.tmpl.bzl", "empty.template.bzl"} {
		stdout.Reset()
		stderr.Reset()
		explicit := filepath.Join(dir, name)
		code = RunWithIO(context.Background(), []string{"-check", explicit}, nil, &stdout, &stderr)
		out = stdout.String() + stderr.String()
		if code == 0 || !strings.Contains(out, name) {
			t.Errorf("explicit %s: exit=%d, want non-zero mentioning %s:\n%s", name, code, name, out)
		}
	}

	// Prove real Starlark files are actually discovered alongside skipped templates.
	for _, name := range []string{"defs.bzl", "BUILD.bazel"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(unformatted), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stdout.Reset()
	stderr.Reset()
	code = RunWithIO(context.Background(), []string{"-check", dir}, nil, &stdout, &stderr)
	out = stdout.String() + stderr.String()
	if code == 0 {
		t.Fatalf("recursive discovery with unformatted real files exited 0:\n%s", out)
	}
	for _, name := range []string{"defs.bzl", "BUILD.bazel"} {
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
