package skytest

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/tester"
)

// TestBailParallelKeepsEarlierFiles ensures -bail with -j > 1 never drops files
// that precede the first failing file in file order, even when a later file
// fails before an earlier file finishes or starts.
func TestBailParallelKeepsEarlierFiles(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		filepath.Join(dir, "01_pass_test.star"),
		filepath.Join(dir, "02_fail_test.star"),
		filepath.Join(dir, "03_fail_fast_test.star"),
		filepath.Join(dir, "04_skipped_test.star"),
	}
	contents := []string{
		"def test_one():\n    assert.eq(1, 1)\n",
		"def test_two():\n    assert.eq(1, 2)\n",
		"def test_three():\n    assert.eq(1, 2)\n",
		"def test_four():\n    assert.eq(1, 1)\n",
	}
	for i, path := range files {
		if err := os.WriteFile(path, []byte(contents[i]), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Hold files 0 and 1 until file 2 (03_fail_fast_test.star) fails and records
	// a stop at index 2, ensuring files preceding index 2 still complete and the
	// earliest failure in file order (index 1) is reported.
	thirdDone := make(chan struct{})
	origRunFile := runFileFn
	runFileFn = func(ctx context.Context, file string, opts tester.Options, selectors []selector) (*tester.FileResult, error) {
		switch filepath.Base(file) {
		case "01_pass_test.star", "02_fail_test.star":
			<-thirdDone
		}
		res, err := origRunFile(ctx, file, opts, selectors)
		if filepath.Base(file) == "03_fail_fast_test.star" {
			close(thirdDone)
		}
		return res, err
	}
	t.Cleanup(func() { runFileFn = origRunFile })

	opts := tester.DefaultOptions()
	opts.FailFast = true
	var stdout, stderr bytes.Buffer
	res, err := runParallel(context.Background(), files, 3, opts, nil, &tester.TextReporter{}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runParallel: %v", err)
	}

	// Must include 01_pass and stop at 02_fail (the first failure in file order),
	// matching -j 1, and must never report 03_fail_fast or 04_skipped.
	if len(res.Files) != 2 {
		names := make([]string, len(res.Files))
		for i, f := range res.Files {
			names[i] = filepath.Base(f.Path)
		}
		t.Fatalf("got %d files %v, want [01_pass_test.star 02_fail_test.star]", len(res.Files), names)
	}
	if got := filepath.Base(res.Files[0].Path); got != "01_pass_test.star" {
		t.Errorf("Files[0] = %q, want 01_pass_test.star", got)
	}
	if got := filepath.Base(res.Files[1].Path); got != "02_fail_test.star" {
		t.Errorf("Files[1] = %q, want 02_fail_test.star", got)
	}
}
