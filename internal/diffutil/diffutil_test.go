package diffutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUnifiedEqual(t *testing.T) {
	if got := Unified("a", "b", []byte("x\n"), []byte("x\n")); got != "" {
		t.Errorf("equal content produced a diff: %q", got)
	}
}

func TestUnifiedFormat(t *testing.T) {
	got := Unified("a/f", "b/f", []byte("one\ntwo\nthree\n"), []byte("one\n2\nthree\n"))
	want := "--- a/f\n+++ b/f\n@@ -1,3 +1,3 @@\n one\n-two\n+2\n three\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Every diff must be accepted by git apply and, applied to the original,
// must reproduce the new content exactly.
func TestUnifiedAppliesWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	many := func(n int, mid string) string {
		var sb strings.Builder
		for i := range n {
			if i == n/2 {
				sb.WriteString(mid)
			} else {
				sb.WriteString("line\n")
			}
		}
		return sb.String()
	}
	cases := []struct{ name, old, new string }{
		{"single line change", "a\n", "b\n"},
		{"no trailing newline both", "a\nb", "a\nc"},
		{"newline added at EOF", "a\nb", "a\nb\n"},
		{"newline removed at EOF", "a\nb\n", "a\nb"},
		{"crlf", "a\r\nb\r\nc\r\n", "a\r\nB\r\nc\r\n"},
		{"crlf no trailing newline", "a\r\nb", "a\r\nc"},
		{"lf to crlf", "a\nb\n", "a\r\nb\r\n"},
		{"insertion", "a\nc\n", "a\nb\nc\n"},
		{"deletion", "a\nb\nc\n", "a\nc\n"},
		{"multiple hunks", many(40, "x\n") + "tail\n", strings.Replace(many(40, "y\n"), "line", "LINE", 1) + "tail\n"},
		{"to empty", "a\nb\n", ""},
		{"from empty", "", "a\nb"},
		{"blank lines", "\n\n\n", "\n\nx\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "f.bzl")
			if err := os.WriteFile(file, []byte(tc.old), 0o644); err != nil {
				t.Fatal(err)
			}
			patch := Unified("a/f.bzl", "b/f.bzl", []byte(tc.old), []byte(tc.new))
			if patch == "" {
				t.Fatal("expected a diff")
			}
			patchFile := filepath.Join(dir, "p.diff")
			if err := os.WriteFile(patchFile, []byte(patch), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"apply", "--check", "p.diff"}, {"apply", "p.diff"}} {
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s\npatch:\n%s", args, err, out, patch)
				}
			}
			got, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.new {
				t.Errorf("applied result = %q, want %q", got, tc.new)
			}
		})
	}
}

func TestHeaderNames(t *testing.T) {
	wd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(wd)
	abs := filepath.Join(wd, "pkg", "f.bzl")
	outsideAbs := filepath.ToSlash(filepath.Join(filepath.Dir(wd), "other", "f.bzl"))
	cases := []struct{ name, path, from, to string }{
		{"relative", "pkg/f.bzl", "a/pkg/f.bzl", "b/pkg/f.bzl"},
		{"dot-slash", "./pkg/../f.bzl", "a/f.bzl", "b/f.bzl"},
		{"absolute inside the working directory", abs, "a/pkg/f.bzl", "b/pkg/f.bzl"},
		{"parent directory", "../f.bzl", "../f.bzl", "../f.bzl"},
		{"absolute outside", outsideAbs, outsideAbs, outsideAbs},
		{"stdin", "<stdin>", "<stdin>", "<stdin>"},
		{"space", "my file.bzl", "a/my file.bzl", "b/my file.bzl"},
		{"tab", "t\tb.bzl", `"a/t\tb.bzl"`, `"b/t\tb.bzl"`},
		{"newline", "n\nb.bzl", `"a/n\nb.bzl"`, `"b/n\nb.bzl"`},
		{"quote and backslash", `q"b\.bzl`, `"a/q\"b\\.bzl"`, `"b/q\"b\\.bzl"`},
		{"control byte", "c\x01.bzl", `"a/c\001.bzl"`, `"b/c\001.bzl"`},
	}
	for _, tc := range cases {
		if tc.name == "quote and backslash" && runtime.GOOS == "windows" {
			continue // backslash is a path separator there
		}
		from, to := headerNames(tc.path)
		if from != tc.from || to != tc.to {
			t.Errorf("%s: headerNames(%q) = %q, %q; want %q, %q", tc.name, tc.path, from, to, tc.from, tc.to)
		}
	}
}

// Files inside the working directory, however they are named on the command
// line, produce a diff that a plain git apply accepts.
func TestUnifiedFileAppliesWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	wd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(wd)
	if err := os.Mkdir("sub", 0o755); err != nil {
		t.Fatal(err)
	}
	names := []string{"sub/f.bzl", "./sub/../sub/f.bzl", filepath.Join(wd, "sub", "f.bzl"),
		"sub/my file.bzl", "sub/t\tb.bzl", `sub/q"b.bzl`, `sub/back\slash.bzl`, "sub/n\nl.bzl"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" && name == `sub/back\slash.bzl` {
				t.Skip("backslash is a path separator on Windows")
			}
			real := filepath.Join(wd, "sub", filepath.Base(filepath.Clean(name)))
			if err := os.WriteFile(real, []byte("a\nb"), 0o644); err != nil {
				t.Skipf("filesystem rejects the name: %v", err)
			}
			if err := os.WriteFile("p.diff", []byte(UnifiedFile(name, []byte("a\nb"), []byte("a\nc\n"))), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("git", "apply", "p.diff").CombinedOutput(); err != nil {
				t.Fatalf("git apply: %v\n%s", err, out)
			}
			if got, _ := os.ReadFile(real); string(got) != "a\nc\n" {
				t.Errorf("patched = %q", got)
			}
		})
	}
}

// An absolute path spelled through a symlinked working directory is still
// recognised as inside it.
func TestHeaderNamesSymlinkedWorkingDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "f.bzl"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Chdir(link) // PWD is the symlinked spelling
	from, to := headerNames(filepath.Join(real, "f.bzl"))
	if from != "a/f.bzl" || to != "b/f.bzl" {
		t.Errorf("headerNames = %q, %q; want a/f.bzl, b/f.bzl", from, to)
	}
}

func TestUnifiedFileSpaceHeaderHasTabDelimiter(t *testing.T) {
	got := UnifiedFile("my file.star", []byte("x=1\n"), []byte("x = 1\n"))
	if !strings.Contains(got, "--- a/my file.star\t\n+++ b/my file.star\t\n") {
		t.Fatalf("ambiguous patch headers: %q", got)
	}
}

func TestSpaceNamedDiffAppliesWithPatch(t *testing.T) {
	if _, err := exec.LookPath("patch"); err != nil {
		t.Skip("patch unavailable")
	}
	wd := t.TempDir()
	t.Chdir(wd)
	name := "my file.star"
	if err := os.WriteFile(name, []byte("x=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("patch", "-p1", "-f")
	cmd.Stdin = strings.NewReader(UnifiedFile(name, []byte("x=1\n"), []byte("x = 1\n")))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("patch: %v\n%s", err, output)
	}
	if got, err := os.ReadFile(name); err != nil || string(got) != "x = 1\n" {
		t.Fatalf("content=%q err=%v", got, err)
	}
}
