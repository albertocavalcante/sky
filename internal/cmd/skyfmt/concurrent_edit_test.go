package skyfmt

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// interferingEngine runs interfere after skyfmt has read the file and before
// it writes the result.
type interferingEngine struct {
	formatter.Engine
	interfere func(formatting string) error
}

func (e interferingEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	if err := e.interfere(path); err != nil {
		return nil, err
	}
	return e.Engine.Format(src, path, kind)
}

func TestWriteKeepsConcurrentEdit(t *testing.T) {
	const edited = "x=1\nnew_work = 2\n"
	path := filepath.Join(t.TempDir(), "a.star")
	other := filepath.Join(filepath.Dir(path), "b.star")
	for _, p := range []string{path, other} {
		if err := os.WriteFile(p, []byte("x=1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Only while a.star is formatted: files are formatted concurrently.
	engine := interferingEngine{formatter.Buildtools, func(formatting string) error {
		if formatting != path {
			return nil
		}
		return os.WriteFile(path, []byte(edited), 0o644)
	}}
	code, stderr := writeWith(t, engine, path, other)
	if code != exitError || !strings.Contains(stderr, "a.star") || !strings.Contains(stderr, "changed while") {
		t.Errorf("exit %d, stderr %q; want %d and a message that a.star changed", code, stderr, exitError)
	}
	assertContent(t, path, edited)
	assertContent(t, other, "x = 1\n") // the other files are still formatted
}

func TestWriteDoesNotRestoreDeletedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.star")
	if err := os.WriteFile(path, []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine := interferingEngine{formatter.Buildtools, func(string) error { return os.Remove(path) }}
	if code, stderr := writeWith(t, engine, path); code != exitError {
		t.Errorf("exit %d, stderr %q; want %d", code, stderr, exitError)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("the deleted file is back: %v", err)
	}
}

func writeWith(t *testing.T, engine formatter.Engine, paths ...string) (code int, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = formatPathsWith(t.Context(), engine, paths, &out, &errOut,
		func(string) rule { return rule{kind: filekind.KindStarlark} },
		func(string) bool { return true }, true, false, false)
	return code, errOut.String()
}

func assertContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}
