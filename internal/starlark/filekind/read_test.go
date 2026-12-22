package filekind

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadConfigFileLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sky.toml")
	for _, size := range []int{0, maxConfigBytes, maxConfigBytes + 1} {
		want := bytes.Repeat([]byte("#"), size)
		if err := os.WriteFile(path, want, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadConfigFile(path)
		if size > maxConfigBytes {
			if err == nil || !strings.Contains(err.Error(), "too large") {
				t.Errorf("%d bytes: error = %v", size, err)
			}
		} else if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%d bytes: got %d, error %v", size, len(got), err)
		}
		// Other files have no limit.
		if got, err := ReadRegularFile(path); err != nil || len(got) != size {
			t.Errorf("ReadRegularFile: %d bytes: got %d, error %v", size, len(got), err)
		}
	}
}
