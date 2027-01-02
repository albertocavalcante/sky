package skytest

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
	dir := t.TempDir()
	for _, name := range []string{"a_test.star", "b_test.star"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("def test_ok():\n    pass\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"-j", "1"}, {"-j", "2"}, {"-json"}, {"-junit"}, {"-markdown"}, {"-github"}} {
		var stderr bytes.Buffer
		code := RunWithIO(context.Background(), append(args, dir), nil, fullDisk{}, &stderr)
		if code != exitError || !strings.Contains(stderr.String(), "skytest: writing output: no space left on device") {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr.String())
		}
	}
}
