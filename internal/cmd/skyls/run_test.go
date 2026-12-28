package skyls

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func TestRunDoesNotChangeProcessLogger(t *testing.T) {
	writer, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
	var out, stderr bytes.Buffer
	code := RunWithIO(context.Background(), []string{"-v"}, strings.NewReader(frame(initMsg)+frame(shutdownMsg)+frame(exitMsg)), &out, &stderr)
	if code != exitOK || !strings.Contains(stderr.String(), "initialize") {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
	if log.Writer() != writer || log.Flags() != flags || log.Prefix() != prefix {
		t.Fatal("RunWithIO changed the process logger")
	}
}

func TestConcurrentRunsKeepLogsSeparate(t *testing.T) {
	type result struct {
		name, log string
		code      int
	}
	results := make(chan result, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			var out, stderr bytes.Buffer
			init := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"rootUri":"file:///%s"}}`, name)
			code := RunWithIO(context.Background(), []string{"-v"}, strings.NewReader(frame(init)+frame(shutdownMsg)+frame(exitMsg)), &out, &stderr)
			results <- result{name, stderr.String(), code}
		}()
	}
	for range 2 {
		r := <-results
		other := "first"
		if r.name == other {
			other = "second"
		}
		if r.code != exitOK || !strings.Contains(r.log, "file:///"+r.name) || strings.Contains(r.log, "file:///"+other) {
			t.Errorf("%s: exit %d, log %q", r.name, r.code, r.log)
		}
	}
}

func frame(body string) string {
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
}

const (
	initMsg     = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	initdMsg    = `{"jsonrpc":"2.0","method":"initialized","params":{}}`
	shutdownMsg = `{"jsonrpc":"2.0","id":2,"method":"shutdown"}`
	exitMsg     = `{"jsonrpc":"2.0","method":"exit"}`
)

func runWith(t *testing.T, stdin io.Reader) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- RunWithIO(context.Background(), nil, stdin, &out, &errOut) }()
	select {
	case code := <-done:
		return code, out.String()
	case <-time.After(5 * time.Second):
		t.Fatal("RunWithIO did not return")
		return 0, ""
	}
}

func TestExitAfterShutdownIsZero(t *testing.T) {
	in := frame(initMsg) + frame(initdMsg) + frame(shutdownMsg) + frame(exitMsg)
	code, out := runWith(t, strings.NewReader(in))
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if !strings.Contains(out, `"id":2,"result":null`) {
		t.Errorf("shutdown response missing result:null: %s", out)
	}
}

func TestExitWithoutShutdownIsOne(t *testing.T) {
	in := frame(initMsg) + frame(initdMsg) + frame(exitMsg)
	if code, _ := runWith(t, strings.NewReader(in)); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
}

// exit must terminate Run even though stdin stays open (blocked in read).
func TestExitReturnsWhileStdinStaysOpen(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	go func() {
		_, _ = io.WriteString(pw, frame(initMsg)+frame(shutdownMsg)+frame(exitMsg))
	}()
	if code, _ := runWith(t, pr); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

func TestEOFWithoutExitIsClean(t *testing.T) {
	if code, _ := runWith(t, strings.NewReader(frame(initMsg))); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

// EOF inside a declared Content-Length is a protocol error, not a clean stop.
// The zero-body case (header block, then immediate EOF) is the one that used
// to be mistaken for a clean end of stream.
func TestTruncatedFrameIsError(t *testing.T) {
	for name, tail := range map[string]string{
		"no body bytes":      "Content-Length: 50\r\n\r\n",
		"partial body bytes": "Content-Length: 50\r\n\r\n{\"jsonrpc\"",
	} {
		in := frame(initMsg) + tail
		if code, _ := runWith(t, strings.NewReader(in)); code != 1 {
			t.Errorf("%s: exit code = %d, want 1", name, code)
		}
	}
}

// blockedWriter never accepts output, like a client that stopped reading.
type blockedWriter struct{ release chan struct{} }

func (w blockedWriter) Write(p []byte) (int, error) { <-w.release; return len(p), nil }

// EOF while responses are still unflushed must not exit 0.
func TestEOFWithUnflushedOutputIsError(t *testing.T) {
	w := blockedWriter{release: make(chan struct{})}
	defer close(w.release)
	var errOut bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- RunWithIO(context.Background(), nil, strings.NewReader(frame(initMsg)), w, &errOut)
	}()
	select {
	case code := <-done:
		if code != 1 {
			t.Errorf("exit code = %d, want 1 (stderr: %s)", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunWithIO did not return")
	}
}

// The program follows the dialects of the project, not only the lsp package.
func TestDialectOfTheProject(t *testing.T) {
	t.Setenv("SKY_CONFIG", "")
	for config, want := range map[string]bool{"": true, "[dialect]\ndefault = \"buck2\"\n": false} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "sky.toml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		root := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(dir), "/")}).String()
		uri := root + "/BUILD"
		init := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"rootUri":%q}}`, root)
		open := fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":%q,"languageId":"starlark","version":1,"text":"cc_library(name = \"x\")\n"}}}`, uri)
		actions := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"textDocument/codeAction","params":{"textDocument":{"uri":%q},"range":{"start":{"line":0,"character":0},"end":{"line":1,"character":0}},"context":{"diagnostics":[]}}}`, uri)
		// shutdown waits for the answer; the end of the input cancels an open request.
		code, out := runWith(t, strings.NewReader(frame(init)+frame(initdMsg)+frame(open)+frame(actions)+frame(shutdownMsg)))
		if code != exitOK || !strings.Contains(out, `"id":3`) || strings.Contains(out, "@rules_cc") != want {
			t.Errorf("config %q: code %d, want a fix that loads Bazel's rules: %v\n%s", config, code, want, out)
		}
	}
}

// The next collection waits until the heap has grown by the block too.
func TestAllocateAfterCollection(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	const size = 64 << 20
	next := func() uint64 {
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return stats.NextGC
	}
	if before := next(); before >= 2*size {
		t.Fatalf("next collection at %d bytes without the block", before)
	}
	var block []byte
	allocateAfterCollection(&block, size)
	defer runtime.KeepAlive(&block)
	for range 500 {
		if next() >= 2*size {
			return
		}
		time.Sleep(10 * time.Millisecond) // the finalizer runs in the background
	}
	t.Errorf("next collection at %d bytes with a block of %d", next(), size)
}
