package skytest

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunWithIOCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	if got := RunWithIO(ctx, []string{"missing.star"}, strings.NewReader(""), &out, &errOut); got != exitError {
		t.Fatalf("exit = %d, stderr=%q", got, errOut.String())
	}
	if out.Len() != 0 || !strings.Contains(errOut.String(), "context canceled") {
		t.Fatalf("stdout=%q stderr=%q", out.String(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if got := RunWithIO(ctx, []string{"--version"}, strings.NewReader(""), &out, &errOut); got != exitOK || out.Len() == 0 {
		t.Fatalf("version exit=%d stdout=%q stderr=%q", got, out.String(), errOut.String())
	}
}

func TestCanceledWatchStillRejectsCoverage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	file := filepath.Join(dir, "test_a.star")
	report := filepath.Join(dir, "coverage.json")
	if err := os.WriteFile(file, []byte("def test_a(): pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, []byte("previous"), 0644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	got := RunWithIO(ctx, []string{"--watch", "--coverage", "--coverprofile=" + report, file}, strings.NewReader(""), &out, &errOut)
	if got != exitError || !strings.Contains(errOut.String(), "coverage") {
		t.Fatalf("exit=%d stderr=%q", got, errOut.String())
	}
	if data, err := os.ReadFile(report); err != nil || string(data) != "previous" {
		t.Fatalf("coverage=%q err=%v", data, err)
	}
}
