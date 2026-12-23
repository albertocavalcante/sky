package repobound

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheck(t *testing.T) {
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(path string) string { return filepath.Join(top, filepath.FromSlash(path)) }
	for _, dir := range []string{"repo/.git", "repo/a/b", "plain/a", "worktree/a"} {
		if err := os.MkdirAll(at(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A linked worktree has a file named .git.
	if err := os.WriteFile(at("worktree/.git"), []byte("gitdir: elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Another name for the same file stands for the spellings that only some
	// file systems accept.
	alias := "worktree/alias"
	if err := os.Link(at("worktree/.git"), at(alias)); err != nil {
		t.Fatal(err)
	}
	// This one is the same directory on HFS+, and a missing one elsewhere.
	zeroWidth := "repo/.g\u200cit"
	_, err = os.Stat(at(zeroWidth))
	hfs := err == nil

	for _, tc := range []struct {
		dir, path string
		ok        bool
	}{
		{"repo", "repo/x", true},
		{"repo/a/b", "repo/x", true},
		{"repo/a/b", "repo/a/b/..x", true},
		{"repo/a/b", "repo/.github/x", true},
		{"repo/a/b", "x", false},
		{"repo/a/b", "repository/x", false},
		{"repo", "repo/.git", false},
		{"repo", "repo/.git/hooks/pre-commit", false},
		{"repo", "repo/.GIT/config", false},
		{"repo", "repo/a/.git/config", false},
		{"worktree/a", "worktree/x", true},
		{"worktree/a", "worktree/.git", false},
		{"worktree/a", alias, false},
		{"repo", zeroWidth + "/config", !hfs},
		{"plain/a", "plain/a/x", true},
		{"plain/a", "plain/x", false},
	} {
		if err := Around(at(tc.dir)).Check(at(tc.path)); (err == nil) != tc.ok {
			t.Errorf("Around(%s).Check(%s) = %v, want ok = %v", tc.dir, tc.path, err, tc.ok)
		}
	}
}
