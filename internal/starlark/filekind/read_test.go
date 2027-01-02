package filekind

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReadRegularFileOfAnySize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.bzl")
	for _, size := range []int{0, 1, 511, 512, 513, 30_000, maxReadHint + 10_000} {
		want := bytes.Repeat([]byte("0123456789#"), size/11+1)[:size]
		if err := os.WriteFile(path, want, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadRegularFile(path)
		if err != nil || got == nil || !bytes.Equal(got, want) {
			t.Errorf("%d bytes: got %d, error %v", size, len(got), err)
		}
	}
}

func TestReadAllWithAWrongSize(t *testing.T) {
	const text = "x = 1\ny = 2\n"
	for _, size := range []int64{0, 1, int64(len(text)) - 1, int64(len(text)), int64(len(text)) + 1, 1000, maxReadHint + 1} {
		got, err := readAll(iotest.OneByteReader(strings.NewReader(text)), size)
		if err != nil || string(got) != text {
			t.Errorf("size %d: got %q, error %v", size, got, err)
		}
	}
	failed := errors.New("disk failed")
	for _, size := range []int64{0, 3, 1000} {
		got, err := readAll(io.MultiReader(strings.NewReader(text), iotest.ErrReader(failed)), size)
		if !errors.Is(err, failed) || string(got) != text {
			t.Errorf("size %d: got %q, error %v", size, got, err)
		}
	}
}

func BenchmarkReadRegularFile(b *testing.B) {
	for _, size := range []int{400, 5_000, 30_000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "a.bzl")
			if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := ReadRegularFile(path); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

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
