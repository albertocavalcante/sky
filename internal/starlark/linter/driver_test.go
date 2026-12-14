package linter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunReportsUnreadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.star")
	if err := os.WriteFile(path, []byte("x = 1\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("file stays readable here (running as root or without permission bits)")
	}
	result, err := NewDriver(NewRegistry()).Run(context.Background(), []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Errors) != 1 || result.Errors[0].Path != path || !strings.HasPrefix(result.Errors[0].Err.Error(), "reading file: ") {
		t.Fatalf("errors = %v", result.Errors)
	}
}
