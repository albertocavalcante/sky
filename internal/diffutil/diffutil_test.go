package diffutil

import (
	"os"
	"os/exec"
	"path/filepath"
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
