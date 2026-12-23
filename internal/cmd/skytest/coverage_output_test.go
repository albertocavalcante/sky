package skytest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// coverageRepo makes a Git repository with one passing test and a sky.toml that
// enables coverage with the given output, and changes to dir inside it.
func coverageRepo(t *testing.T, output, dir string) (repo, outside string) {
	t.Helper()
	top := t.TempDir()
	repo, outside = filepath.Join(top, "repo"), filepath.Join(top, "outside")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, "sub"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(repo, "sky.toml"), "[test.coverage]\nenabled = true\noutput = '"+output+"'\n")
	write(t, filepath.Join(repo, "sub", "a_test.star"), "def test_a():\n    assert.eq(1, 1)\n")
	t.Chdir(filepath.Join(repo, dir))
	return repo, outside
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func linkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// A config comes with the repository, so its coverage path must not replace
// files elsewhere. The refusal has to come before the stale report is removed.
func TestConfigCoverageOutputStaysInRepository(t *testing.T) {
	const kept = "keep me"
	refused := func(t *testing.T, victim string, args ...string) {
		t.Helper()
		write(t, victim, kept)
		code, _, stderr := runSkytest(t, append(args, "-r", ".")...)
		if code != exitError || !strings.Contains(stderr, "test.coverage.output") || !strings.Contains(stderr, "-coverprofile") {
			t.Errorf("exit = %d, stderr = %q; want %d naming the setting and the flag", code, stderr, exitError)
		}
		if b, err := os.ReadFile(victim); err != nil || string(b) != kept {
			t.Errorf("file changed: %q, %v", b, err)
		}
	}

	t.Run("parent directory", func(t *testing.T) {
		_, outside := coverageRepo(t, "../outside/victim", ".")
		refused(t, filepath.Join(outside, "victim"))
	})
	t.Run("absolute path", func(t *testing.T) {
		victim := filepath.Join(t.TempDir(), "victim")
		coverageRepo(t, victim, ".")
		refused(t, victim)
	})
	t.Run("linked directory", func(t *testing.T) {
		repo, outside := coverageRepo(t, "out/victim", ".")
		linkOrSkip(t, outside, filepath.Join(repo, "out"))
		refused(t, filepath.Join(outside, "victim"))
	})
	t.Run("git directory", func(t *testing.T) {
		repo, _ := coverageRepo(t, ".git/config", ".")
		refused(t, filepath.Join(repo, ".git", "config"))
	})
	t.Run("link to git directory", func(t *testing.T) {
		repo, _ := coverageRepo(t, "out/config", ".")
		linkOrSkip(t, ".git", filepath.Join(repo, "out"))
		refused(t, filepath.Join(repo, ".git", "config"))
	})
	t.Run("config named by flag", func(t *testing.T) {
		repo, outside := coverageRepo(t, "../outside/victim", ".")
		refused(t, filepath.Join(outside, "victim"), "-config", filepath.Join(repo, "sky.toml"))
	})
	t.Run("config of a clone, from its parent directory", func(t *testing.T) {
		repo, _ := coverageRepo(t, "victim", ".")
		t.Chdir("..")
		refused(t, filepath.Join(filepath.Dir(repo), "victim"), "-config", filepath.Join("repo", "sky.toml"))
	})
	t.Run("without git", func(t *testing.T) {
		repo, outside := coverageRepo(t, "../outside/victim", ".")
		if err := os.Remove(filepath.Join(repo, ".git")); err != nil {
			t.Fatal(err)
		}
		refused(t, filepath.Join(outside, "victim"))
	})
}

func TestConfigCoverageOutputInsideRepository(t *testing.T) {
	written := func(t *testing.T, path string, args ...string) {
		t.Helper()
		code, _, stderr := runSkytest(t, append(args, "-r", ".")...)
		if code != exitOK {
			t.Fatalf("exit = %d, stderr = %q", code, stderr)
		}
		if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "total_lines") {
			t.Errorf("report = %q, %v", b, err)
		}
	}

	t.Run("up to the repository root", func(t *testing.T) {
		repo, _ := coverageRepo(t, "../cov.json", "sub")
		written(t, filepath.Join(repo, "cov.json"))
	})
	t.Run("absolute path", func(t *testing.T) {
		repo, _ := coverageRepo(t, "unused", ".")
		out := filepath.Join(repo, "cov.json")
		write(t, filepath.Join(repo, "sky.toml"), "[test.coverage]\nenabled = true\noutput = '"+out+"'\n")
		written(t, out)
	})
	t.Run("a linked report is replaced, not followed", func(t *testing.T) {
		repo, outside := coverageRepo(t, "cov.json", ".")
		victim := filepath.Join(outside, "victim")
		write(t, victim, "keep me")
		linkOrSkip(t, victim, filepath.Join(repo, "cov.json"))
		written(t, filepath.Join(repo, "cov.json"))
		if b, _ := os.ReadFile(victim); string(b) != "keep me" {
			t.Errorf("link target changed: %q", b)
		}
	})
	// The person running skytest may write wherever they like.
	t.Run("flag outside the repository", func(t *testing.T) {
		_, outside := coverageRepo(t, "../outside/refused", ".")
		out := filepath.Join(outside, "cov.json")
		written(t, out, "-coverprofile", out)
	})
	t.Run("shared config of another place", func(t *testing.T) {
		repo, outside := coverageRepo(t, "unused", ".")
		config := filepath.Join(outside, "ci.toml")
		write(t, config, "[test.coverage]\nenabled = true\noutput = 'cov.json'\n")
		written(t, filepath.Join(repo, "cov.json"), "-config", config)
	})
	// -coverprofile would not help here, so the message must not suggest it.
	t.Run("missing directory", func(t *testing.T) {
		coverageRepo(t, "missing/cov.json", ".")
		code, _, stderr := runSkytest(t, "-r", ".")
		if code != exitError || !strings.Contains(stderr, "missing") || strings.Contains(stderr, "-coverprofile") {
			t.Errorf("exit = %d, stderr = %q", code, stderr)
		}
	})
	t.Run("coverage off", func(t *testing.T) {
		_, outside := coverageRepo(t, "../outside/victim", ".")
		if code, _, stderr := runSkytest(t, "-coverage=false", "-r", "."); code != exitOK {
			t.Errorf("exit = %d, stderr = %q", code, stderr)
		}
		if _, err := os.Stat(filepath.Join(outside, "victim")); !os.IsNotExist(err) {
			t.Errorf("unexpected report: %v", err)
		}
	})
}
