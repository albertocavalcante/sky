package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// gatedServer holds textDocument/rename until the didChange that follows it
// on the wire has been handled, forcing the interleaving that used to let the
// handler read the replaced document.
type gatedServer struct {
	*Server
	changed chan struct{}
}

func (g *gatedServer) Handle(ctx context.Context, req *Request) (any, error) {
	switch req.Method {
	case "textDocument/rename":
		<-g.changed
	case "textDocument/didChange":
		defer close(g.changed)
	}
	return g.Server.Handle(ctx, req)
}

func TestRequestSeesDocumentAsReceived(t *testing.T) {
	var out syncBuffer
	srv := &gatedServer{Server: NewServer(nil), changed: make(chan struct{})}
	uri := "file:///swap.star"
	in := frame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`) +
		frame(`{"jsonrpc":"2.0","method":"initialized","params":{}}`) +
		frame(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"`+uri+`","languageId":"starlark","version":1,"text":"a = 1\nb = 2\nprint(a)\n"}}}`) +
		frame(`{"jsonrpc":"2.0","id":2,"method":"textDocument/rename","params":{"textDocument":{"uri":"`+uri+`"},"position":{"line":0,"character":0},"newName":"c"}}`) +
		// The declarations swap: line 0 is now b, not a.
		frame(`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"textDocument":{"uri":"`+uri+`","version":2},"contentChanges":[{"text":"b = 2\na = 1\nprint(a)\n"}]}}`)
	conn := NewConn(&mockConn{Reader: strings.NewReader(in), Writer: &out}, srv)
	srv.SetConn(conn)
	if err := conn.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, r := range decodeResponses(t, out.String()) {
		if string(r["id"]) != "2" {
			continue
		}
		var e ResponseError
		if err := json.Unmarshal(r["error"], &e); err != nil || e.Code != CodeContentModified {
			t.Fatalf("rename response = %s, want ContentModified error", out.String())
		}
		return
	}
	t.Fatal("no rename response")
}

func TestPreparedRequestUnchangedDocumentIsAnswered(t *testing.T) {
	s := NewServer(nil)
	openDoc(s, "file:///ok.star", "a = 1\nprint(a)\n")
	req := &Request{
		Method: "textDocument/references",
		Params: json.RawMessage(`{"textDocument":{"uri":"file:///ok.star"},"position":{"line":0,"character":0},"context":{"includeDeclaration":true}}`),
	}
	s.PrepareRequest(req)
	if req.snapshot == nil {
		t.Fatal("no snapshot taken")
	}
	if _, err := s.Handle(context.Background(), req); err != nil {
		t.Fatalf("unchanged document must be answered: %v", err)
	}
	openDoc(s, "file:///ok.star", "a = 1\nprint(a)\n") // same text, replaced document
	_, err := s.Handle(context.Background(), req)
	var re *ResponseError
	if !errors.As(err, &re) || re.Code != CodeContentModified {
		t.Fatalf("err = %v, want ContentModified", err)
	}
}

func TestHeaderLimits(t *testing.T) {
	run := func(in string) error {
		conn := NewConn(&mockConn{Reader: strings.NewReader(in), Writer: &syncBuffer{}},
			HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))
		return conn.Run(context.Background())
	}
	body := `{"jsonrpc":"2.0","method":"x"}`
	cl := "Content-Length: 30\r\n"
	if len(body) != 30 {
		t.Fatalf("test body length = %d", len(body))
	}

	t.Run("huge line", func(t *testing.T) {
		in := "X-Fill: " + strings.Repeat("a", 1<<20) + "\r\n" + cl + "\r\n" + body
		if err := run(in); !errors.Is(err, errHeaderTooLarge) {
			t.Fatalf("err = %v, want errHeaderTooLarge", err)
		}
	})
	// The next two cases stay far below the block cap, so only the per-line
	// cap can tell them apart.
	t.Run("line just over the cap", func(t *testing.T) {
		in := "X-Fill: " + strings.Repeat("a", maxHeaderLine-len("X-Fill: \r\n")+1) + "\r\n" + cl + "\r\n" + body
		if err := run(in); !errors.Is(err, errHeaderTooLarge) {
			t.Fatalf("err = %v, want errHeaderTooLarge", err)
		}
	})
	t.Run("line just under the cap", func(t *testing.T) {
		in := "X-Fill: " + strings.Repeat("a", maxHeaderLine-len("X-Fill: \r\n")-1) + "\r\n" + cl + "\r\n" + body
		if err := run(in); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("oversized header block", func(t *testing.T) {
		// Every line is under the per-line cap; only the total is too big.
		line := "X-Fill: " + strings.Repeat("a", maxHeaderLine-len("X-Fill: \r\n")-1) + "\r\n"
		in := strings.Repeat(line, maxHeaderBytes/len(line)+2) + cl + "\r\n" + body
		if err := run(in); !errors.Is(err, errHeaderTooLarge) {
			t.Fatalf("err = %v, want errHeaderTooLarge", err)
		}
	})
	t.Run("large but allowed", func(t *testing.T) {
		line := "X-Fill: " + strings.Repeat("a", 1000) + "\r\n"
		in := strings.Repeat(line, 20) + cl + "\r\n" + body
		if err := run(in); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestRunCancelsHandlersOnEOF(t *testing.T) {
	started := make(chan struct{})
	h := HandlerFunc(func(ctx context.Context, _ *Request) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	conn := NewConn(&mockConn{
		Reader: strings.NewReader(frame(`{"jsonrpc":"2.0","id":1,"method":"block"}`)),
		Writer: &syncBuffer{},
	}, h)
	done := make(chan error, 1)
	go func() { done <- conn.Run(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run hangs on EOF while a handler waits for ctx.Done()")
	}
	select {
	case <-started:
	default:
		t.Fatal("handler never ran")
	}
}

// The final notification holds the read loop open so EOF cannot stand in for
// cancellation. The handlers cannot complete before the cancel frames arrive.
func TestCancelRequestByID(t *testing.T) {
	for _, tc := range []struct{ name, id, cancel, other string }{
		{"integer", "7", "7", `"7"`},
		{"escaped string", `"\u0037"`, `"7"`, "7"},
		{"empty string", `""`, `""`, "0"},
		{"negative", "-2", "-2", "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out syncBuffer
			release := make(chan struct{})
			done := make(chan struct{}, 2)
			h := HandlerFunc(func(ctx context.Context, r *Request) (any, error) {
				switch r.Method {
				case "finish":
					close(release)
					for range 2 {
						select {
						case <-done:
						case <-time.After(3 * time.Second):
							t.Error("request did not complete")
							return nil, nil
						}
					}
				case "cancelled", "kept":
					defer func() { done <- struct{}{} }()
					<-release
					if (ctx.Err() != nil) != (r.Method == "cancelled") {
						t.Errorf("%s: context error %v", r.Method, ctx.Err())
					}
					// Even a handler ignoring cancellation must not send stale data.
					return "answer", nil
				default:
					t.Errorf("unexpected handler invocation: %s", r.Method)
				}
				return nil, nil
			})
			request := func(id, method string) string {
				return frame(`{"jsonrpc":"2.0","id":` + id + `,"method":"` + method + `"}`)
			}
			cancel := func(id string) string {
				return frame(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":` + id + `}}`)
			}
			in := cancel(tc.other) + request(tc.id, "cancelled") + request(tc.other, "kept") + cancel("null") + cancel("{}") + cancel(tc.cancel) + cancel(tc.cancel) + frame(`{"jsonrpc":"2.0","method":"finish"}`)
			conn := NewConn(&mockConn{Reader: strings.NewReader(in), Writer: &out}, h)
			if err := conn.Run(t.Context()); err != nil {
				t.Fatal(err)
			}
			resps := decodeResponses(t, out.String())
			if len(resps) != 2 {
				t.Fatalf("responses: %s", out.String())
			}
			seen := map[string]bool{}
			for _, resp := range resps {
				id := string(resp["id"])
				if seen[id] {
					t.Fatalf("duplicate response: %s", id)
				}
				seen[id] = true
				switch id {
				case tc.id:
					var e ResponseError
					if json.Unmarshal(resp["error"], &e) != nil || e.Code != CodeRequestCancelled || resp["result"] != nil {
						t.Errorf("expected cancellation: %s", resp)
					}
				case tc.other:
					if string(resp["result"]) != `"answer"` || resp["error"] != nil {
						t.Errorf("expected normal response: %s", resp)
					}
				default:
					t.Errorf("unexpected response id: %s", id)
				}
			}
		})
	}
}

type responseFrames chan string

func (frames responseFrames) Write(p []byte) (int, error) {
	frames <- string(p)
	return len(p), nil
}

func TestCancelRequestIDReuse(t *testing.T) {
	frames := make(responseFrames, 4)
	var first []map[string]json.RawMessage
	handler := HandlerFunc(func(ctx context.Context, r *Request) (any, error) {
		switch r.Method {
		case "wait":
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(3 * time.Second):
				t.Error("request was not interrupted")
			}
		case "barrier":
			for range 2 {
				select {
				case data := <-frames:
					first = append(first, decodeResponses(t, data)...)
				case <-time.After(3 * time.Second):
					t.Error("missing response before reuse")
					return nil, nil
				}
			}
		case "reuse":
			return "fresh", nil
		default:
			t.Errorf("unexpected dispatch %s", r.Method)
		}
		return nil, nil
	})
	in := frame(`{"jsonrpc":"2.0","id":1,"method":"wait"}`) +
		frame(`{"jsonrpc":"2.0","id":1,"method":"shutdown"}`) +
		frame(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":1}}`) +
		frame(`{"jsonrpc":"2.0","method":"barrier"}`) +
		frame(`{"jsonrpc":"2.0","id":1,"method":"reuse"}`)
	conn := NewConn(&mockConn{Reader: strings.NewReader(in), Writer: frames}, handler)
	if err := conn.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 || len(frames) != 1 {
		t.Fatalf("first responses %v, remaining %d", first, len(frames))
	}
	for i, code := range []int{CodeInvalidRequest, CodeRequestCancelled} {
		var e ResponseError
		if json.Unmarshal(first[i]["error"], &e) != nil || e.Code != code {
			t.Errorf("response %d: %s", i, first[i])
		}
	}
	got := decodeResponses(t, <-frames)
	if len(got) != 1 || string(got[0]["result"]) != `"fresh"` {
		t.Errorf("reuse: %v", got)
	}
}

func TestPreparedRequestRetainsShutdownState(t *testing.T) {
	server := NewServer(nil)
	server.initialized = true
	before := &Request{Method: "unknown"}
	server.PrepareRequest(before)
	_, _ = server.handleShutdown(context.Background())
	_, err := server.Handle(context.Background(), before)
	var response *ResponseError
	if !errors.As(err, &response) || response.Code != CodeMethodNotFound {
		t.Fatalf("earlier request: %v", err)
	}
	after := &Request{Method: "unknown"}
	server.PrepareRequest(after)
	_, err = server.Handle(context.Background(), after)
	if !errors.As(err, &response) || response.Code != CodeInvalidRequest {
		t.Fatalf("later request: %v", err)
	}
}

func TestShutdownDrainWaitsForPriorRequests(t *testing.T) {
	first, second := make(chan struct{}), make(chan struct{})
	close(first)
	started, result := make(chan struct{}), make(chan bool, 1)
	go func() {
		close(started)
		result <- drainRequests(context.Background(), []<-chan struct{}{first, second}, time.Second)
	}()
	<-started
	select {
	case <-result:
		t.Fatal("drain returned before prior request completed")
	default:
	}
	close(second)
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("drain timed out")
		}
	case <-time.After(time.Second):
		t.Fatal("drain did not finish")
	}
}

func TestShutdownDrainBoundedAndCancelled(t *testing.T) {
	blocked := make(chan struct{})
	if drainRequests(context.Background(), []<-chan struct{}{blocked}, 0) {
		t.Fatal("blocked request outlived grace")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if drainRequests(ctx, []<-chan struct{}{blocked}, time.Second) {
		t.Fatal("cancelled drain succeeded")
	}
}

type shutdownGateServer struct {
	*Server
	started, release, shutdownSeen chan struct{}
}

func (s *shutdownGateServer) Handle(ctx context.Context, req *Request) (any, error) {
	switch req.Method {
	case "test/before":
		close(s.started)
		select {
		case <-s.release:
			return s.Server.Handle(ctx, req)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case "shutdown":
		defer close(s.shutdownSeen)
	}
	return s.Server.Handle(ctx, req)
}

func TestShutdownDrainsPriorTransportRequest(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	var output syncBuffer
	server := &shutdownGateServer{Server: NewServer(nil), started: make(chan struct{}), release: make(chan struct{}), shutdownSeen: make(chan struct{})}
	server.initialized = true
	conn := NewConn(&mockConn{Reader: pr, Writer: &output}, server)
	output.conn = conn
	done := make(chan error, 1)
	go func() { done <- conn.Run(context.Background()) }()
	if _, err := io.WriteString(pw, frame(`{"jsonrpc":"2.0","id":1,"method":"test/before"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	if _, err := io.WriteString(pw, frame(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`)); err != nil {
		t.Fatal(err)
	}
	close(server.release)
	select {
	case <-server.shutdownSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown not processed")
	}
	if _, err := io.WriteString(pw, frame(`{"jsonrpc":"2.0","id":3,"method":"test/after"}`)); err != nil {
		t.Fatal(err)
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("connection did not stop")
	}
	replies := decodeResponses(t, output.String())
	codes := map[string]int{}
	for _, r := range replies {
		var e ResponseError
		if json.Unmarshal(r["error"], &e) == nil {
			codes[string(r["id"])] = e.Code
		}
	}
	if codes["1"] != CodeMethodNotFound || codes["3"] != CodeInvalidRequest {
		t.Fatalf("unexpected responses: %v", replies)
	}
}

func TestExitCancelsRequestAfterShutdownDrainTimeout(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	var output syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := &shutdownGateServer{Server: NewServer(cancel), started: make(chan struct{}), release: make(chan struct{}), shutdownSeen: make(chan struct{})}
	server.initialized = true
	conn := NewConn(&mockConn{Reader: pr, Writer: &output}, server)
	output.conn = conn
	done := make(chan error, 1)
	go func() { done <- conn.Run(ctx) }()
	if _, err := io.WriteString(pw, frame(`{"jsonrpc":"2.0","id":1,"method":"test/before"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	if _, err := io.WriteString(pw, frame(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.shutdownSeen:
	case <-time.After(shutdownDrainGrace + 2*time.Second):
		t.Fatal("shutdown drain did not time out")
	}
	if _, err := io.WriteString(pw, frame(`{"jsonrpc":"2.0","method":"exit"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("exit did not cancel pending request")
	}
}

func TestPreparedHandlersUseSnapshotDocument(t *testing.T) {
	const uri = "file:///snap.star"
	const v1 = "def alpha():\n    x = 1\n    return x\n"
	const v2 = "def beta():\n    y = 2\n    return y\n"

	methods := []struct {
		method string
		params string
	}{
		{"textDocument/formatting", `{"textDocument":{"uri":"` + uri + `"}}`},
		{"textDocument/documentSymbol", `{"textDocument":{"uri":"` + uri + `"}}`},
		{"textDocument/foldingRange", `{"textDocument":{"uri":"` + uri + `"}}`},
		{"textDocument/codeAction", `{"textDocument":{"uri":"` + uri + `"},"range":{"start":{"line":0,"character":0},"end":{"line":3,"character":0}},"context":{"diagnostics":[]}}`},
		{"textDocument/references", `{"textDocument":{"uri":"` + uri + `"},"position":{"line":1,"character":4},"context":{"includeDeclaration":true}}`},
		{"textDocument/prepareRename", `{"textDocument":{"uri":"` + uri + `"},"position":{"line":1,"character":4}}`},
		{"textDocument/semanticTokens/full", `{"textDocument":{"uri":"` + uri + `"}}`},
		{"textDocument/inlayHint", `{"textDocument":{"uri":"` + uri + `"},"range":{"start":{"line":0,"character":0},"end":{"line":3,"character":0}}}`},
	}

	for _, tc := range methods {
		t.Run(tc.method, func(t *testing.T) {
			s := NewServer(nil)
			openDoc(s, uri, v1)
			req := &Request{Method: tc.method, ID: rawID(1), Params: json.RawMessage(tc.params)}
			s.PrepareRequest(req)
			if req.snapshot == nil {
				t.Fatalf("%s: PrepareRequest did not capture snapshot", tc.method)
			}

			// Mutate s.documents to v2 after PrepareRequest: route must still see v1,
			// and Handle must report CodeContentModified.
			openDoc(s, uri, v2)
			res, err := s.route(context.Background(), req)
			if err != nil {
				t.Fatalf("%s: route failed: %v", tc.method, err)
			}
			raw, _ := json.Marshal(res)
			if tc.method == "textDocument/documentSymbol" && !strings.Contains(string(raw), `"alpha"`) {
				t.Errorf("documentSymbol routed against new doc instead of snapshot: %s", raw)
			}
			if _, err := s.Handle(context.Background(), req); err == nil {
				t.Fatalf("%s: expected CodeContentModified after doc swap", tc.method)
			} else if re, ok := err.(*ResponseError); !ok || re.Code != CodeContentModified {
				t.Fatalf("%s: err = %v, want CodeContentModified", tc.method, err)
			}
		})
	}
}
