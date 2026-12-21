package skyplugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestServeWithConfig(t *testing.T) {
	var stdout, stderr bytes.Buffer
	env := map[string]string{"SKY_PLUGIN": "1"}
	cfg := ServeConfig{Context: context.Background(), Args: []string{"hello"}, Stdout: &stdout, Stderr: &stderr, Getenv: func(k string) string { return env[k] }}
	p := Plugin{Metadata: Metadata{Name: "demo"}}
	cfg.RunWithIO = func(ctx context.Context, args []string, out, errOut io.Writer) error {
		if ctx != cfg.Context || len(args) != 1 || args[0] != "hello" {
			t.Fatal("context or args changed")
		}
		if _, err := fmt.Fprint(out, "output"); err != nil {
			t.Fatal(err)
		}
		return errors.New("failure")
	}
	if got := ServeWithConfig(p, cfg); got != 1 || stdout.String() != "output" || !strings.Contains(stderr.String(), "failure") {
		t.Fatalf("code=%d stdout=%q stderr=%q", got, &stdout, &stderr)
	}
	stdout.Reset()
	stderr.Reset()
	env["SKY_PLUGIN_MODE"] = "metadata"
	if got := ServeWithConfig(p, cfg); got != 0 || !strings.Contains(stdout.String(), `"api_version":1`) {
		t.Fatalf("code=%d stdout=%q", got, &stdout)
	}
	delete(env, "SKY_PLUGIN")
	stdout.Reset()
	if got := ServeWithConfig(p, cfg); got != 1 || !strings.Contains(stderr.String(), "sky demo") {
		t.Fatalf("code=%d stderr=%q", got, &stderr)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestServeWithConfigMetadataWriteFailure(t *testing.T) {
	cfg := ServeConfig{Stdout: failingWriter{}, Stderr: &bytes.Buffer{}, Getenv: func(k string) string {
		if k == "SKY_PLUGIN" {
			return "1"
		}
		if k == "SKY_PLUGIN_MODE" {
			return "metadata"
		}
		return ""
	}}
	if got := ServeWithConfig(Plugin{}, cfg); got != 1 {
		t.Fatalf("got %d", got)
	}
}

func TestServeWithConfigLegacyRun(t *testing.T) {
	var stderr bytes.Buffer
	cfg := ServeConfig{Args: []string{}, Stderr: &stderr, Getenv: func(k string) string {
		if k == "SKY_PLUGIN" {
			return "1"
		}
		return ""
	}}
	called := false
	code := ServeWithConfig(Plugin{Run: func(_ context.Context, args []string) error {
		called = true
		if len(args) != 0 {
			t.Fatalf("unexpected args: %v", args)
		}
		return nil
	}}, cfg)
	if code != 0 || !called {
		t.Fatalf("code=%d called=%v", code, called)
	}
	if got := ServeWithConfig(Plugin{}, cfg); got != 1 || !strings.Contains(stderr.String(), "not configured") {
		t.Fatalf("code=%d stderr=%q", got, &stderr)
	}
}
