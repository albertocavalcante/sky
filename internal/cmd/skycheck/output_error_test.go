package skycheck

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestUnwritableOutputFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.star")
	if err := os.WriteFile(file, []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{file}, {"--json", file}, {"--format=rich", file}, {"--format=sarif", file}} {
		var stderr bytes.Buffer
		code := RunWithIO(context.Background(), args, nil, fullDisk{}, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), "no space left on device") {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}
