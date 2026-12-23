package tester

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.starlark.net/starlark"
)

// snapshotRepo makes a Git repository with a test directory, and returns the
// repository, a directory outside it and a manager for one test in it.
func snapshotRepo(t *testing.T, update bool) (repo, outside string, sm *SnapshotManager) {
	t.Helper()
	top := t.TempDir()
	repo, outside = filepath.Join(top, "repo"), filepath.Join(top, "outside")
	for _, dir := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, "pkg"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sm = NewSnapshotManager(update)
	sm.SetContext(filepath.Join(repo, "pkg", "a_test.star"), "test_a")
	return repo, outside, sm
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func dirNames(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

// A link that comes with the repository must not make a test create files
// somewhere else.
func TestSnapshotDirectoryLinkOutsideIsRefused(t *testing.T) {
	for _, tc := range []struct{ name, link string }{
		{"snapshots directory", "pkg/__snapshots__"},
		{"directory of the test file", "pkg/__snapshots__/a_test"},
	} {
		for _, target := range []string{"outside", "outside/missing", "repo/.git"} {
			t.Run(tc.name+" to "+target, func(t *testing.T) {
				repo, outside, sm := snapshotRepo(t, false)
				link := filepath.Join(repo, filepath.FromSlash(tc.link))
				if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
					t.Fatal(err)
				}
				symlink(t, filepath.Join(filepath.Dir(repo), filepath.FromSlash(target)), link)
				if err := sm.Compare(starlark.String("v"), "n"); err == nil {
					t.Error("want an error")
				}
				if got := dirNames(t, outside) + dirNames(t, filepath.Join(repo, ".git")); got != "" {
					t.Errorf("created %q", got)
				}
			})
		}
	}
}

// A linked baseline must not show another file in the diff, or replace it.
func TestSnapshotFileLinkIsConfined(t *testing.T) {
	const secret = "secret-content"
	for _, target := range []string{"outside/x.snap", "repo/.git/config", "repo/.git/x.snap", "repo/.env"} {
		for _, update := range []bool{false, true} {
			name := target
			if update {
				name += " with update"
			}
			t.Run(name, func(t *testing.T) {
				repo, _, sm := snapshotRepo(t, update)
				victim := filepath.Join(filepath.Dir(repo), filepath.FromSlash(target))
				writeTestFile(t, victim, secret)
				link := filepath.Join(repo, "pkg", "__snapshots__", "a_test", "test_a__n.snap")
				if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
					t.Fatal(err)
				}
				symlink(t, victim, link)
				err := sm.Compare(starlark.String("v"), "n")
				if err == nil {
					t.Error("want an error")
				} else if strings.Contains(err.Error(), secret) {
					t.Errorf("error shows the file: %v", err)
				}
				if b, _ := os.ReadFile(victim); string(b) != secret {
					t.Errorf("file changed: %q", b)
				}
			})
		}
	}
}

// Bazel links the test and its baselines, file by file, into a directory that is
// not in the repository. They can be compared there, but not changed.
func TestSnapshotLinkedTogetherWithTest(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		update, ok  bool
	}{
		{"equal", "v", false, true},
		{"equal with update", "v", true, true},
		{"different", "w", false, false},
		{"different with update", "w", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, runfiles, sm := snapshotRepo(t, tc.update)
			const snap = "pkg/__snapshots__/a_test/test_a__n.snap"
			for path, content := range map[string]string{"pkg/a_test.star": "", snap: `"v"`} {
				writeTestFile(t, filepath.Join(repo, path), content)
				if err := os.MkdirAll(filepath.Join(runfiles, filepath.Dir(path)), 0o755); err != nil {
					t.Fatal(err)
				}
				symlink(t, filepath.Join(repo, path), filepath.Join(runfiles, path))
			}
			sm.SetContext(filepath.Join(runfiles, "pkg", "a_test.star"), "test_a")
			if err := sm.Compare(starlark.String(tc.value), "n"); (err == nil) != tc.ok {
				t.Errorf("err = %v, want ok = %v", err, tc.ok)
			}
			if b, _ := os.ReadFile(filepath.Join(repo, snap)); string(b) != `"v"` {
				t.Errorf("baseline changed: %q", b)
			}
		})
	}
}

// A repository can link to a test of another one and to its snapshots directory.
// That must not add files there.
func TestSnapshotLinkedTestDoesNotCreate(t *testing.T) {
	for _, update := range []bool{false, true} {
		other, repo, sm := snapshotRepo(t, update)
		snapshots := filepath.Join(other, "pkg", "__snapshots__")
		writeTestFile(t, filepath.Join(other, "pkg", "a_test.star"), "")
		for _, dir := range []string{snapshots, filepath.Join(repo, "pkg")} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		symlink(t, filepath.Join(other, "pkg", "a_test.star"), filepath.Join(repo, "pkg", "a_test.star"))
		symlink(t, snapshots, filepath.Join(repo, "pkg", "__snapshots__"))
		sm.SetContext(filepath.Join(repo, "pkg", "a_test.star"), "test_a")
		if err := sm.Compare(starlark.String("v"), "n"); err == nil {
			t.Errorf("update %v: want an error", update)
		}
		if got := dirNames(t, snapshots); got != "" {
			t.Errorf("update %v: created %q", update, got)
		}
	}
}

// Links between the snapshots of one repository keep working.
func TestSnapshotLinksInsideRepository(t *testing.T) {
	t.Run("directory", func(t *testing.T) {
		repo, _, sm := snapshotRepo(t, false)
		shared := filepath.Join(repo, "shared")
		if err := os.Mkdir(shared, 0o755); err != nil {
			t.Fatal(err)
		}
		symlink(t, filepath.Join("..", "shared"), filepath.Join(repo, "pkg", "__snapshots__"))
		if err := sm.Compare(starlark.String("v"), "n"); err != nil {
			t.Fatal(err)
		}
		if got := dirNames(t, filepath.Join(shared, "a_test")); got != "test_a__n.snap" {
			t.Errorf("shared directory has %q", got)
		}
	})
	t.Run("file", func(t *testing.T) {
		repo, _, sm := snapshotRepo(t, true)
		target := filepath.Join(repo, "shared", "base.snap")
		writeTestFile(t, target, "old")
		link := filepath.Join(repo, "pkg", "__snapshots__", "a_test", "test_a__n.snap")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		symlink(t, target, link)
		if err := sm.Compare(starlark.String("v"), "n"); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(target); string(b) != `"v"` {
			t.Errorf("target = %q", b)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("link was replaced (%v)", err)
		}
	})
	t.Run("repository reached through a link", func(t *testing.T) {
		repo, _, sm := snapshotRepo(t, false)
		alias := filepath.Join(filepath.Dir(repo), "alias")
		symlink(t, repo, alias)
		sm.SetContext(filepath.Join(alias, "pkg", "a_test.star"), "test_a")
		if err := sm.Compare(starlark.String("v"), "n"); err != nil {
			t.Fatal(err)
		}
	})
}
