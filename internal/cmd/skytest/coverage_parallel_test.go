package skytest

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/coverage"
)

// Test files that share a module report into one collector. The counts must not
// depend on how many of them run at the same time.
func TestCoverageOfParallelFiles(t *testing.T) {
	const files = 12
	tree := map[string]string{
		"MODULE.bazel": "",
		"lib.bzl":      "def f(n):\n    if n % 3 == 0:\n        return 0\n    for _ in range(n):\n        x = n\n    return 1\n\ndef unused():\n    return 2\n",
	}
	wantLib := map[int]int{1: files, 2: files, 3: 0, 4: 0, 5: 0, 6: 0, 8: files, 9: 0}
	for i := range files {
		tree[fmt.Sprintf("t%d_test.star", i)] = fmt.Sprintf("load('//:lib.bzl', 'f')\ndef test_a():\n    f(%d)\n", i)
		if i%3 == 0 {
			wantLib[3]++
		} else {
			wantLib[4]++
			wantLib[5] += i
			wantLib[6]++
		}
	}
	dir := t.TempDir()
	for name, body := range tree {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, workers := range []string{"1", "4"} {
		out := filepath.Join(t.TempDir(), "coverage.json")
		var stdout, stderr bytes.Buffer
		if code := RunWithIO(context.Background(), []string{"-coverage", "-coverprofile", out, "-j", workers, dir}, nil, &stdout, &stderr); code != exitOK {
			t.Fatalf("-j %s: exit = %d\n%s%s", workers, code, stdout.String(), stderr.String())
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		report, err := coverage.DecodeJSON(data)
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Files) != files+1 {
			t.Errorf("-j %s: files = %v", workers, report.FilePaths())
		}
		for path, fc := range report.Files {
			want := map[int]int{1: 1, 2: 1, 3: 1}
			if path == filepath.Join(real, "lib.bzl") {
				want = wantLib
			}
			if !maps.Equal(fc.Lines.Hits, want) {
				t.Errorf("-j %s: %s: hits = %v, want %v", workers, filepath.Base(path), fc.Lines.Hits, want)
			}
		}
	}
}
