//go:build unix

package skylint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixHelperEnv = "SKYLINT_FIX_HELPER"

// TestFixHelper is the child process of TestFixWriteFailureKeepsOriginal.
func TestFixHelper(t *testing.T) {
	file := os.Getenv(fixHelperEnv)
	if file == "" {
		t.Skip("child process only")
	}
	var out, errb bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--fix", file}, nil, &out, &errb)
	if code == exitError && strings.Contains(errb.String(), "failed to write fixes") {
		os.Exit(3)
	}
	os.Exit(0)
}

// A --fix write that fails midway (file size limit) must leave the original.
func TestFixWriteFailureKeepsOriginal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "big.bzl")
	src := fixableSrc + strings.Repeat("# padding so the file needs more than one block\n", 30)
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `ulimit -f 1 && exec "$0" -test.run='^TestFixHelper$'`, os.Args[0])
	cmd.Env = append(os.Environ(), fixHelperEnv+"="+file)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("child did not fail the write cleanly (err=%v): %s", err, out)
	}
	if b, _ := os.ReadFile(file); string(b) != src {
		t.Errorf("original damaged: %d bytes, want %d", len(b), len(src))
	}
	if ents, _ := os.ReadDir(filepath.Dir(file)); len(ents) != 1 {
		t.Errorf("leftover files: %v", ents)
	}
}

// A file that is also reachable through a symlink is fixed and written once.
func TestFixWritesEachRealFileOnce(t *testing.T) {
	const src = "\"\"\"D.\"\"\"\n\nX = PACKAGE_NAME\n"
	const want = "\"\"\"D.\"\"\"\n\nX = native.package_name()\n"
	setup := func(t *testing.T) {
		t.Helper()
		t.Chdir(t.TempDir())
		for _, dir := range []string{"sub", "outside"} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"sub/b.bzl", "sub/z.bzl", "outside/o.bzl"} {
			if err := os.WriteFile(name, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for link, target := range map[string]string{"sub/a.bzl": "b.bzl", "sub/c.bzl": "b.bzl", "dir": "sub"} {
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
		}
	}
	run := func(t *testing.T, args ...string) (string, string, int) {
		t.Helper()
		var out, stderr bytes.Buffer
		code := RunWithIO(context.Background(), args, nil, &out, &stderr)
		return out.String(), stderr.String(), code
	}

	t.Run("fix", func(t *testing.T) {
		setup(t)
		out, stderr, code := run(t, "--fix", "sub", "dir")
		if code != exitOK || !strings.Contains(stderr, "Fixed 2 issue(s) in 2 file(s)") {
			t.Fatalf("exit %d\n%s%s", code, out, stderr)
		}
		for _, name := range []string{"sub/b.bzl", "sub/z.bzl"} {
			if got, _ := os.ReadFile(name); string(got) != want {
				t.Errorf("%s = %q", name, got)
			}
		}
		for _, name := range []string{"sub/a.bzl", "sub/c.bzl"} {
			if fi, err := os.Lstat(name); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("%s is no longer a symlink (%v)", name, err)
			}
		}
		if got, _ := os.ReadFile("outside/o.bzl"); string(got) != src {
			t.Errorf("unlisted file changed: %q", got)
		}
	})
	t.Run("diff", func(t *testing.T) {
		setup(t)
		out, stderr, _ := run(t, "--fix", "--diff", "sub")
		if strings.Count(out, "+X = native") != 2 || !strings.Contains(out, "sub/b.bzl") || strings.Contains(out, "sub/a.bzl") {
			t.Errorf("diff:\n%s%s", out, stderr)
		}
	})
}

// On a case-insensitive file system two spellings name one file. Hard links
// are different: replacing one leaves the other with the old content.
func TestFixOtherSpellingsAndHardLinks(t *testing.T) {
	const src = "\"\"\"D.\"\"\"\n\nX = PACKAGE_NAME\n"
	const want = "\"\"\"D.\"\"\"\n\nX = native.package_name()\n"
	t.Chdir(t.TempDir())
	if err := os.Mkdir("Sub", 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{"Sub/s.bzl", "h1.bzl", "link1.bzl", "z.bzl"}
	for _, name := range files {
		if err := os.WriteFile(name, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link("link1.bzl", "link2.bzl"); err != nil {
		t.Fatal(err)
	}
	files = append(files, "link2.bzl")
	args := append([]string{"--fix", "H1.bzl"}, files...)
	if _, err := os.Stat("H1.bzl"); err == nil {
		args = append(args, "sub/s.bzl")
	} else { // another file
		if err := os.WriteFile("H1.bzl", []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, "H1.bzl")
	}
	wantReport := fmt.Sprintf("Fixed %d issue(s) in %d file(s)", len(files), len(files))
	var out, stderr bytes.Buffer
	if code := RunWithIO(context.Background(), args, nil, &out, &stderr); code != exitOK || !strings.Contains(stderr.String(), wantReport) {
		t.Errorf("exit %d\n%s%s", code, out.String(), stderr.String())
	}
	for _, name := range files {
		if got, _ := os.ReadFile(name); string(got) != want {
			t.Errorf("%s = %q", name, got)
		}
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(files) { // Sub holds one file
		t.Errorf("entries = %v, want %d", entries, len(files))
	}
}
