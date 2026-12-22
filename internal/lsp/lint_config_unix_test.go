//go:build darwin || linux

package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// A file can become a FIFO after the check and before it is opened.
func TestConfigReplacedByFIFO(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for _, name := range []string{".skylint.json", "sky.toml", "config.sky"} {
		base := t.TempDir()
		path := filepath.Join(base, name)
		createTestFile(t, base, name, "{}")
		swap := func() {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Error(err)
			}
		}
		s, _ := projectServer(t)
		done := make(chan struct{})
		if name == ".skylint.json" {
			read := s.lintDrivers.read
			s.lintDrivers.read = func(source lintconfig.Source) (*linter.Config, error) { swap(); return read(source) }
			go func() { defer close(done); s.lintDrivers.forDir(base) }()
		} else {
			load := s.dialects.load
			s.dialects.load = func(source lintconfig.Source) (*choice.Classifier, error) { swap(); return load(source) }
			go func() { defer close(done); s.getDialectAndKind(pathToURI(filepath.Join(base, "a.bzl"))) }()
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			if f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
			t.Fatalf("%s: waiting for a writer", name)
		}
	}
}

// Reading a FIFO would wait for a writer for ever.
func TestLintConfigRefusesFIFO(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for _, name := range []string{".skylint.json", "sky.toml"} {
		base := t.TempDir()
		path := filepath.Join(base, name)
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		d := newLintDrivers(nil)
		problem := make(chan string, 1)
		go func() {
			_, p := d.forDir(base)
			problem <- p
		}()
		select {
		case p := <-problem:
			if !strings.Contains(p, "not a regular file") {
				t.Errorf("%s: problem = %q", name, p)
			}
		case <-time.After(5 * time.Second):
			// Release the blocked open before leaving the test.
			if f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
			t.Fatalf("%s: waiting for a writer", name)
		}
	}
}
