package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func runFrames(t *testing.T, in string) []map[string]json.RawMessage {
	t.Helper()
	var out syncBuffer
	conn := NewConn(&mockConn{Reader: strings.NewReader(in), Writer: &out},
		HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))
	out.conn = conn
	if err := conn.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return decodeResponses(t, out.String())
}

func TestRequestFieldValidation(t *testing.T) {
	for name, body := range map[string]string{
		"method null":     `{"jsonrpc":"2.0","id":1,"method":null}`,
		"method missing":  `{"jsonrpc":"2.0","id":1}`,
		"method empty":    `{"jsonrpc":"2.0","id":1,"method":""}`,
		"jsonrpc missing": `{"id":1,"method":"x"}`,
		"jsonrpc 1.0":     `{"jsonrpc":"1.0","id":1,"method":"x"}`,
		"id object":       `{"jsonrpc":"2.0","id":{},"method":"x"}`,
		"id bool":         `{"jsonrpc":"2.0","id":true,"method":"x"}`,
		"id null":         `{"jsonrpc":"2.0","id":null,"method":"x"}`,
	} {
		resps := runFrames(t, frame(body))
		if len(resps) != 1 {
			t.Errorf("%s: responses = %v", name, resps)
			continue
		}
		var e ResponseError
		_ = json.Unmarshal(resps[0]["error"], &e)
		if e.Code != CodeInvalidRequest {
			t.Errorf("%s: code = %d, want %d", name, e.Code, CodeInvalidRequest)
		}
	}
}

func TestClientResponsesAreIgnored(t *testing.T) {
	resps := runFrames(t, frame(`{"jsonrpc":"2.0","id":3,"result":null}`)+frame(`{"jsonrpc":"2.0","id":4,"method":"ping"}`))
	if len(resps) != 1 || string(resps[0]["id"]) != "4" {
		t.Errorf("responses = %v", resps)
	}
}

// A client that never reads must get its connection terminated once the
// outbound queue cap is exceeded, instead of growing memory without bound.
func TestOverloadedClientIsDisconnected(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	w := &stallWriter{Reader: pr, release: make(chan struct{})}
	defer close(w.release)
	var conn *Conn
	conn = NewConn(w, HandlerFunc(func(context.Context, *Request) (any, error) {
		for i := 0; i < maxQueuedMessages+10; i++ {
			_ = conn.Notify(context.Background(), "x", nil)
		}
		return nil, nil
	}))
	go func() { _, _ = io.WriteString(pw, frame(`{"jsonrpc":"2.0","method":"spam"}`)) }()

	errc := make(chan error, 1)
	go func() { errc <- conn.Run(context.Background()) }()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrOutput) {
			t.Errorf("Run err = %v, want ErrOutput", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("overloaded connection was not terminated")
	}
	conn.outMu.Lock()
	n := len(conn.outQueue)
	conn.outMu.Unlock()
	if n > maxQueuedMessages {
		t.Errorf("queue grew to %d", n)
	}
}

// EOF while output is blocked must not look like a clean shutdown.
func TestEOFWithBlockedOutputReportsError(t *testing.T) {
	w := &stallWriter{
		Reader:  strings.NewReader(frame(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)),
		release: make(chan struct{}),
	}
	defer close(w.release)
	conn := NewConn(w, HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))
	err := conn.Run(context.Background())
	if !errors.Is(err, ErrOutput) {
		t.Errorf("Run err = %v, want ErrOutput", err)
	}
}

func TestInvalidRequestPreservesValidID(t *testing.T) {
	for _, tc := range []struct{ body, id string }{
		{`{"jsonrpc":"1.0","id":42,"method":"x"}`, `42`},
		{`{"jsonrpc":"2.0","id":"abc","method":null}`, `"abc"`},
		{`{"jsonrpc":"2.0","id":true,"method":"x"}`, `null`},
		{`{"jsonrpc":5,"id":7,"method":"x"}`, `7`},
	} {
		resp := runFrames(t, frame(tc.body))
		if len(resp) != 1 || string(resp[0]["id"]) != tc.id {
			t.Errorf("%s: got %v, want id %s", tc.body, resp, tc.id)
		}
	}
}

func TestBadParamsReturnsInvalidParamsRegression(t *testing.T) {
	server := NewServer(nil)
	server.initialized = true
	req := &Request{JSONRPC: "2.0", ID: rawID(9), Method: "textDocument/completion", Params: json.RawMessage(`"wrong-type"`)}
	result, err := server.Handle(context.Background(), req)
	var out syncBuffer
	conn := NewConn(&mockConn{Reader: strings.NewReader(""), Writer: &out}, server)
	out.conn = conn
	conn.respond(req, result, err)
	responses := decodeResponses(t, out.String())
	if len(responses) != 1 {
		t.Fatalf("responses: %v", responses)
	}
	var responseError ResponseError
	if err := json.Unmarshal(responses[0]["error"], &responseError); err != nil {
		t.Fatal(err)
	}
	if responseError.Code != CodeInvalidParams {
		t.Errorf("got code %d, want %d", responseError.Code, CodeInvalidParams)
	}
}

func TestInternalJSONErrorRemainsInternal(t *testing.T) {
	var destination string
	err := json.Unmarshal([]byte(`42`), &destination)
	var out syncBuffer
	conn := NewConn(&mockConn{Reader: strings.NewReader(""), Writer: &out}, HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))
	out.conn = conn
	conn.respond(&Request{ID: rawID(1)}, nil, err)
	responses := decodeResponses(t, out.String())
	var responseError ResponseError
	if len(responses) != 1 {
		t.Fatalf("responses: %v", responses)
	}
	if err := json.Unmarshal(responses[0]["error"], &responseError); err != nil {
		t.Fatal(err)
	}
	if responseError.Code != CodeInternalError {
		t.Errorf("got code %d, want internal error", responseError.Code)
	}
}

func TestInvalidParamsErrorIsBounded(t *testing.T) {
	server := NewServer(nil)
	server.initialized = true
	params := json.RawMessage(`{"textDocument":{"uri":"file:///x.star"},"position":{"line":` + strings.Repeat("9", 100000) + `,"character":0}}`)
	_, err := server.Handle(context.Background(), &Request{Method: "textDocument/completion", Params: params})
	var response *ResponseError
	if !errors.As(err, &response) || response.Code != CodeInvalidParams {
		t.Fatalf("got %v", err)
	}
	if len(response.Message) > 200 {
		t.Fatalf("error message is %d bytes", len(response.Message))
	}
}

func TestOutQueueReusesBackingAndReleasesAfterBurst(t *testing.T) {
	t.Run("steady state reuses backing slice without retention", func(t *testing.T) {
		var out syncBuffer
		conn := NewConn(&mockConn{Reader: strings.NewReader(""), Writer: &out},
			HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))

		var firstBacking *[]byte
		for i := range 20 {
			if err := conn.Notify(context.Background(), "m", i); err != nil {
				t.Fatal(err)
			}
			if !conn.flush(time.Second) {
				t.Fatalf("iter %d: flush failed", i)
			}
			conn.outMu.Lock()
			qLen, qCap := len(conn.outQueue), cap(conn.outQueue)
			var ptr *[]byte
			var slot0 []byte
			if qCap > 0 {
				resliced := conn.outQueue[:1]
				ptr = unsafe.SliceData(resliced)
				slot0 = resliced[0]
			}
			conn.outMu.Unlock()
			if qLen != 0 || qCap == 0 {
				t.Fatalf("iter %d: len=%d cap=%d, want len=0 cap>0", i, qLen, qCap)
			}
			if slot0 != nil {
				t.Fatalf("iter %d: popped slot was not nilled", i)
			}
			if i == 0 {
				firstBacking = ptr
			} else if ptr != firstBacking {
				t.Fatalf("iter %d: backing pointer changed (%p != %p), slice churned", i, ptr, firstBacking)
			}
		}
	})

	t.Run("burst drain releases shifted backing array", func(t *testing.T) {
		w := &stallWriter{Reader: strings.NewReader(""), release: make(chan struct{})}
		conn := NewConn(w, HandlerFunc(func(context.Context, *Request) (any, error) { return nil, nil }))

		for i := range 64 {
			if err := conn.Notify(context.Background(), "burst", i); err != nil {
				t.Fatal(err)
			}
		}
		close(w.release)
		if !conn.flush(3 * time.Second) {
			t.Fatal("burst flush failed")
		}
		conn.outMu.Lock()
		qLen, qCap, shifted := len(conn.outQueue), cap(conn.outQueue), conn.outShifted
		conn.outMu.Unlock()
		if qLen != 0 || qCap != 0 || shifted {
			t.Fatalf("after burst drain: len=%d cap=%d shifted=%v, want 0, 0, false", qLen, qCap, shifted)
		}
	})
}
