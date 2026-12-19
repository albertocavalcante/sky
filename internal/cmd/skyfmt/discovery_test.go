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
