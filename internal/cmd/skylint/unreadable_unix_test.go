//go:build unix

package skylint

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnreadableDirectoryKeepsOtherFiles(t *testing.T) {
	root := t.TempDir()
	good, blocked := filepath.Join(root, "a.bzl"), filepath.Join(root, "z-blocked")
	if err := os.WriteFile(good, []byte("load(\":deps.bzl\", \"unused\")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
	if _, err := os.ReadDir(blocked); err == nil {
		t.Skip("permissions do not prevent directory reads")
	}
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"--format=json", root}, nil, &out, &stderr)
	if code != exitError || !strings.Contains(out.String(), "a.bzl") || !strings.Contains(stderr.String(), "z-blocked") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
	out.Reset()
	stderr.Reset()
	code = RunWithIO(context.Background(), []string{"--format=sarif", root}, nil, &out, &stderr)
	if code != exitError || !strings.Contains(out.String(), "a.bzl") || !strings.Contains(out.String(), "z-blocked") {
		t.Fatalf("SARIF exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}

}
