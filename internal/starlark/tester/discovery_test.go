package tester

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDiscoverFilesSkipsHiddenAndVendoredDirs(t *testing.T) {
	root := t.TempDir()
	files := []string{
		"a_test.star",
		"sub/b_test.star",
		".git/c_test.star",
		"node_modules/pkg/d_test.star",
		"sub/vendor/e_test.star",
		".hidden/x/f_test.star",
	}
	for _, rel := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("def test_x(): pass\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	relPaths := func(paths []string) []string {
		out := make([]string, 0, len(paths))
		for _, f := range paths {
			r, _ := filepath.Rel(root, f)
			out = append(out, filepath.ToSlash(r))
		}
		sort.Strings(out)
		return out
	}

	got, err := DiscoverFiles(root, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	wantRecursive := []string{
		"a_test.star",
		"sub/b_test.star",
		"sub/vendor/e_test.star",
	}
	if diff := cmp.Diff(wantRecursive, relPaths(got)); diff != "" {
		t.Errorf("recursive discovery mismatch (-want +got):\n%s", diff)
	}

	// Naming a skipped directory explicitly still searches it.
	got, err = DiscoverFiles(filepath.Join(root, "node_modules"), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	wantExplicit := []string{"node_modules/pkg/d_test.star"}
	if diff := cmp.Diff(wantExplicit, relPaths(got)); diff != "" {
		t.Errorf("explicit discovery mismatch (-want +got):\n%s", diff)
	}
}

func TestExpandPathsGlobDirectoriesAndDuplicatePaths(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "suite")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "x_test.star")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	inputs := []string{
		filepath.Join(root, "s*"),
		file,
		filepath.Join(dir, ".", "x_test.star"),
	}
	got, err := ExpandPaths(inputs, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{file}, got); diff != "" {
		t.Fatalf("ExpandPaths mismatch (-want +got):\n%s", diff)
	}
}

func TestDiscoveryFollowsRegularSymlinksAndLiteralGlobMatches(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(realDir, "actual.star")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(realDir, "linked_test.star")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	dangling := filepath.Join(realDir, "dangling[_test.star")
	if err := os.Symlink(filepath.Join(root, "missing"), dangling); err != nil {
		t.Fatal(err)
	}

	files, err := DiscoverFiles(realDir, nil, false)
	if err != nil {
		t.Fatalf("DiscoverFiles failed: %v", err)
	}
	if diff := cmp.Diff([]string{link}, files); diff != "" {
		t.Fatalf("DiscoverFiles mismatch (-want +got):\n%s", diff)
	}

	alias := filepath.Join(root, "alias")
	if err := os.Symlink(realDir, alias); err != nil {
		t.Fatal(err)
	}
	files, err = ExpandPaths([]string{alias}, nil, false)
	if err != nil {
		t.Fatalf("ExpandPaths(alias) failed: %v", err)
	}
	wantAlias := []string{filepath.Join(alias, "linked_test.star")}
	if diff := cmp.Diff(wantAlias, files); diff != "" {
		t.Fatalf("symlink root mismatch (-want +got):\n%s", diff)
	}

	files, err = ExpandPaths([]string{filepath.Join(realDir, "*")}, nil, false)
	if err != nil {
		t.Fatalf("glob with dangling metacharacter symlink: %v", err)
	}
	for _, file := range files {
		if file == dangling {
			t.Fatalf("included dangling symlink: %v", files)
		}
	}
}

func TestDiscoveryRejectsFIFO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mkfifo unavailable")
	}
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("mkfifo unavailable")
	}

	root := t.TempDir()
	fifo := filepath.Join(root, "fifo_test.star")
	if out, err := exec.Command(mkfifo, fifo).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %s: %v", out, err)
	}

	link := filepath.Join(root, "linked_test.star")
	if err := os.Symlink(fifo, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	files, err := DiscoverFiles(root, nil, false)
	if err != nil || len(files) != 0 {
		t.Fatalf("discovered %v, %v", files, err)
	}
	if _, err := ExpandPaths([]string{link}, nil, false); err == nil {
		t.Fatal("explicit FIFO symlink accepted")
	}
}
