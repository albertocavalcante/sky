package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadRequest(t *testing.T) {
	input := "Content-Length: 52\r\n\r\n{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"test\",\"params\":{}}"

	conn := NewConn(&mockConn{
		Reader: bytes.NewReader([]byte(input)),
		Writer: io.Discard,
	}, nil)

	req, err := conn.readRequest()
	if err != nil {
		t.Fatalf("readRequest failed: %v", err)
	}

	if req.Method != "test" {
		t.Errorf("Method = %q, want %q", req.Method, "test")
	}
	if req.ID == nil {
		t.Error("ID should not be nil")
	}
}

func TestWriteResponse(t *testing.T) {
	var buf syncBuffer
	conn := NewConn(&mockConn{
		Reader: bytes.NewReader(nil),
		Writer: &buf,
	}, nil)
	buf.conn = conn

	id := json.RawMessage(`1`)
	resp := &Response{
		JSONRPC: "2.0",
		ID:      &id,
		Result:  map[string]string{"status": "ok"},
	}

	if err := conn.writeResponse(resp); err != nil {
		t.Fatalf("writeResponse failed: %v", err)
	}

	output := buf.String()
	if !bytes.Contains([]byte(output), []byte("Content-Length:")) {
		t.Error("output should contain Content-Length header")
	}
	if !bytes.Contains([]byte(output), []byte(`"result"`)) {
		t.Error("output should contain result field")
	}
}

// A result that cannot be encoded must not leave the client without an answer.
func TestRunAnswersIfResultCannotBeEncoded(t *testing.T) {
	const body = `{"jsonrpc":"2.0","id":7,"method":"test"}`
	var buf syncBuffer
	conn := NewConnWithLogger(&mockConn{
		Reader: strings.NewReader(fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)),
		Writer: &buf,
	}, HandlerFunc(func(context.Context, *Request) (any, error) { return func() {}, nil }), log.New(io.Discard, "", 0))
	buf.conn = conn
	if err := conn.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); !strings.Contains(got, `"id":7,"error":{"code":-32603,`) {
		t.Errorf("answer = %q, want an internal error for request 7", got)
	}
}

func TestResponseError(t *testing.T) {
	err := &ResponseError{
		Code:    CodeMethodNotFound,
		Message: "method not found",
	}

	if err.Error() != "jsonrpc error -32601: method not found" {
		t.Errorf("Error() = %q, want %q", err.Error(), "jsonrpc error -32601: method not found")
	}
}

func TestHandlerFunc(t *testing.T) {
	called := false
	h := HandlerFunc(func(ctx context.Context, req *Request) (any, error) {
		called = true
		return "ok", nil
	})

	result, err := h.Handle(context.Background(), &Request{Method: "test"})
	if err != nil {
		t.Fatalf("Handle failed: %v", err)
	}
	if !called {
		t.Error("handler was not called")
	}
	if result != "ok" {
		t.Errorf("result = %v, want %q", result, "ok")
	}
}

func TestCloseWaitsForInFlightHandlers(t *testing.T) {
	// Build a single request message.
	msg := `Content-Length: 52` + "\r\n\r\n" +
		`{"jsonrpc":"2.0","id":1,"method":"slow","params":{}}`

	var handlerDone atomic.Bool
	var buf bytes.Buffer

	handler := HandlerFunc(func(_ context.Context, _ *Request) (any, error) {
		time.Sleep(50 * time.Millisecond)
		handlerDone.Store(true)
		return "ok", nil
	})

	conn := NewConn(&mockConn{
		Reader: bytes.NewReader([]byte(msg)),
		Writer: &buf,
	}, handler)

	// Run reads the one request then hits EOF and returns.
	if err := conn.Run(context.Background()); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Close must block until the handler goroutine finishes.
	if err := conn.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	if !handlerDone.Load() {
		t.Error("Close returned before in-flight handler completed")
	}
}

type mockConn struct {
	io.Reader
	io.Writer
}

func (m *mockConn) Close() error {
	return nil
}

func TestTruncatedFrameIsError(t *testing.T) {
	conn := NewConn(&mockConn{
		Reader: strings.NewReader("Content-Length: 5\r\n\r\n"),
		Writer: io.Discard,
	}, HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))
	if err := conn.Run(context.Background()); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("Run err = %v, want non-EOF error", err)
	}

	// Truncated headers too.
	conn = NewConn(&mockConn{Reader: strings.NewReader("Content-Len"), Writer: io.Discard}, nil)
	if err := conn.Run(context.Background()); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("truncated header err = %v, want non-EOF error", err)
	}

	// Clean EOF between messages is fine.
	conn = NewConn(&mockConn{Reader: strings.NewReader(""), Writer: io.Discard}, nil)
	if err := conn.Run(context.Background()); err != nil {
		t.Errorf("clean EOF err = %v, want nil", err)
	}
}

func TestInvalidRequestStructureIsInvalidRequest(t *testing.T) {
	var out syncBuffer
	in := frame(`{"jsonrpc":"2.0","id":1,"method":17}`)
	conn := NewConn(
		&mockConn{Reader: strings.NewReader(in), Writer: &out},
		HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }),
	)
	if err := conn.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	resps := decodeResponses(t, out.String())
	if len(resps) != 1 {
		t.Fatalf("resps = %v, want 1", resps)
	}
	var e ResponseError
	if err := json.Unmarshal(resps[0]["error"], &e); err != nil {
		t.Fatal(err)
	}
	if e.Code != CodeInvalidRequest {
		t.Errorf("code = %d, want %d", e.Code, CodeInvalidRequest)
	}
}

// closableReader unblocks Read when closed, like a pipe.
type closableReader struct {
	startOnce sync.Once
	closeOnce sync.Once
	started   chan struct{}
	ch        chan struct{}
	done      chan struct{}
}

func (r *closableReader) Read([]byte) (int, error) {
	r.startOnce.Do(func() { close(r.started) })
	defer close(r.done)
	<-r.ch
	return 0, io.ErrClosedPipe
}
func (r *closableReader) Write(p []byte) (int, error) { return len(p), nil }
func (r *closableReader) Close() error {
	r.closeOnce.Do(func() { close(r.ch) })
	return nil
}

func TestRunCancelJoinsReaderGoroutine(t *testing.T) {
	r := &closableReader{
		started: make(chan struct{}),
		ch:      make(chan struct{}),
		done:    make(chan struct{}),
	}
	conn := NewConn(r, HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- conn.Run(ctx) }()

	<-r.started
	cancel()

	select {
	case err := <-errc:
		t.Logf("Run returned: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return")
	}
	select {
	case <-r.done:
	case <-time.After(time.Second):
		t.Fatal("reader goroutine leaked after cancel")
	}
}

// stallWriter never completes a write until released, like a client that
// is not reading its stdin.
type stallWriter struct {
	io.Reader
	release chan struct{}
}

func (w *stallWriter) Write(p []byte) (int, error) { <-w.release; return len(p), nil }
func (w *stallWriter) Close() error                { return nil }

func TestExitNotBlockedByStalledClient(t *testing.T) {
	uri := "file:///stall.star"
	var in bytes.Buffer
	in.WriteString(frame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	in.WriteString(frame(`{"jsonrpc":"2.0","method":"initialized","params":{}}`))
	in.WriteString(frame(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"` + uri + `","languageId":"starlark","version":1,"text":"x = 1\n"}}}`))
	in.WriteString(frame(`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"` + uri + `","version":2},"contentChanges":[{"text":"x = 2\n"}]}}`))
	in.WriteString(frame(`{"jsonrpc":"2.0","method":"exit"}`))

	w := &stallWriter{Reader: &in, release: make(chan struct{})}
	defer close(w.release)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := NewServer(cancel)
	conn := NewConn(w, srv)
	srv.SetConn(conn)

	done := make(chan struct{})
	go func() {
		_ = conn.Run(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run deadlocked with a client that never reads")
	}
	if _, exited := srv.ExitStatus(); !exited {
		t.Error("exit was never processed")
	}
}
