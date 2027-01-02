package skytest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeStarFile(t *testing.T, dir, name, content string) string {
	t.Helper()

	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create parent directory for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func writeTempStarFile(t *testing.T, name, content string) string {
	t.Helper()
	return writeStarFile(t, t.TempDir(), name, content)
}

func mustPassSkytest(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()

	code, stdout, stderr := runSkytest(t, args...)
	if code != exitOK {
		t.Fatalf(
			"runSkytest(%v) = %d, want %d\nstdout:\n%s\nstderr:\n%s",
			args,
			code,
			exitOK,
			stdout,
			stderr,
		)
	}
	return stdout, stderr
}

func mustFailSkytest(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()

	code, stdout, stderr = runSkytest(t, args...)
	if code == exitOK {
		t.Fatalf(
			"runSkytest(%v) = %d, want non-zero\nstdout:\n%s\nstderr:\n%s",
			args,
			code,
			stdout,
			stderr,
		)
	}
	return code, stdout, stderr
}

func mustExitSkytest(t *testing.T, wantCode int, args ...string) (stdout, stderr string) {
	t.Helper()

	code, stdout, stderr := runSkytest(t, args...)
	if code != wantCode {
		t.Fatalf(
			"runSkytest(%v) = %d, want %d\nstdout:\n%s\nstderr:\n%s",
			args,
			code,
			wantCode,
			stdout,
			stderr,
		)
	}
	return stdout, stderr
}

func requireOutputContains(t *testing.T, label, output string, substrings ...string) {
	t.Helper()

	for _, want := range substrings {
		if !strings.Contains(output, want) {
			t.Errorf("%s missing %q\ngot:\n%s", label, want, output)
		}
	}
}

func requireOutputNotContains(t *testing.T, label, output string, substrings ...string) {
	t.Helper()

	for _, unwanted := range substrings {
		if strings.Contains(output, unwanted) {
			t.Errorf("%s unexpectedly contains %q\ngot:\n%s", label, unwanted, output)
		}
	}
}
