package workdir

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestAbsIsFilepathAbs(t *testing.T) {
	t.Chdir(t.TempDir())
	var dir Dir
	var none *Dir
	for _, path := range []string{"", ".", "..", "a", "a/../b", "./a//b/", "../../x", filepath.Join(t.TempDir(), "a", "..", "b")} {
		want, err := filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := dir.Abs(path); got != want || err != nil {
			t.Errorf("Abs(%q) = %q, %v, want %q", path, got, err, want)
		}
		if got, err := none.Abs(path); got != want || err != nil {
			t.Errorf("without a Dir: Abs(%q) = %q, %v, want %q", path, got, err, want)
		}
	}
}

// The directory is looked up once.
func TestAbsKeepsTheFirstDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses filepath.Abs")
	}
	t.Chdir(t.TempDir())
	var dir Dir
	first, err := dir.Abs("a")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if got, err := dir.Abs("a"); got != first || err != nil {
		t.Errorf("Abs after a change of directory = %q, %v, want %q", got, err, first)
	}
}

func BenchmarkAbs(b *testing.B) {
	var dir Dir
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := dir.Abs("pkg/defs.bzl"); err != nil {
				b.Error(err)
			}
		}
	})
}
