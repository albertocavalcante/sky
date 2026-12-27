package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func waitDiagnosticTest(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("diagnostic barrier timed out")
	}
}

func diagnosticJobDone(s *Server, uri string) <-chan struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.diagnosticJobs[uri].done
}

// releaseChannel ensures a failing test cannot strand its worker.
func releaseChannel(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	return release, unblock
}

func TestAsyncDiagnosticsSuppressesStaleVersion(t *testing.T) {
	s, out := publishRecorder(t)
	s.diagnosticDelay = 0
	uri := "file:///diagnostics.star"
	openDoc(s, uri, "initial")
	started := make(chan struct{})
	release, unblock := releaseChannel(t)
	s.diagnosticAnalyzer = func(_ context.Context, _ string, content string) []protocol.Diagnostic {
		if content == "old" {
			close(started)
			<-release
		}
		return []protocol.Diagnostic{{Message: content}}
	}
	sendDidChange(t, s, uri, 2, `[{"text":"old"}]`)
	oldDone := diagnosticJobDone(s, uri)
	waitDiagnosticTest(t, started)
	sendDidChange(t, s, uri, 3, `[{"text":"new"}]`)
	newDone := diagnosticJobDone(s, uri)
	waitDiagnosticTest(t, newDone)
	unblock()
	waitDiagnosticTest(t, oldDone)
	messages := decodeResponses(t, out.String())
	if len(messages) != 1 {
		t.Fatalf("got %d publishes: %v", len(messages), messages)
	}
	var params struct {
		Version     *int32                `json:"version"`
		Diagnostics []protocol.Diagnostic `json:"diagnostics"`
	}
	if err := json.Unmarshal(messages[0]["params"], &params); err != nil {
		t.Fatal(err)
	}
	if params.Version == nil || *params.Version != 3 || len(params.Diagnostics) != 1 || params.Diagnostics[0].Message != "new" {
		t.Fatalf("unexpected publish: %+v", params)
	}
}

func TestAsyncDiagnosticsCloseAndShutdownCancel(t *testing.T) {
	for _, action := range []string{"close", "shutdown", "stop"} {
		t.Run(action, func(t *testing.T) {
			s, out := publishRecorder(t)
			s.diagnosticDelay = 0
			uri := "file:///diagnostics.star"
			openDoc(s, uri, "initial")
			started := make(chan struct{})
			release, unblock := releaseChannel(t)
			s.diagnosticAnalyzer = func(context.Context, string, string) []protocol.Diagnostic {
				close(started)
				<-release
				return []protocol.Diagnostic{{Message: "stale"}}
			}
			sendDidChange(t, s, uri, 2, `[{"text":"old"}]`)
			done := diagnosticJobDone(s, uri)
			waitDiagnosticTest(t, started)
			if action == "close" {
				_, _ = s.handleDidClose(context.Background(), json.RawMessage(`{"textDocument":{"uri":"`+uri+`"}}`))
			} else if action == "shutdown" {
				_, _ = s.handleShutdown(context.Background())
			} else {
				s.StopBackground()
			}
			unblock()
			waitDiagnosticTest(t, done)
			messages := decodeResponses(t, out.String())
			if action != "close" && len(messages) != 0 {
				t.Fatalf("publish after %s: %v", action, messages)
			}
			if action == "close" {
				if len(messages) != 1 {
					t.Fatalf("close messages: %v", messages)
				}
				var p protocol.PublishDiagnosticsParams
				if err := json.Unmarshal(messages[0]["params"], &p); err != nil || len(p.Diagnostics) != 0 {
					t.Fatalf("close did not clear diagnostics: %+v, %v", p, err)
				}
			}
		})
	}
}

func TestAsyncDiagnosticsDebounceCancelledBeforeAnalysis(t *testing.T) {
	s, _ := publishRecorder(t)
	s.diagnosticDelay = time.Hour
	uri := "file:///debounce.star"
	openDoc(s, uri, "initial")
	called := make(chan struct{}, 1)
	s.diagnosticAnalyzer = func(context.Context, string, string) []protocol.Diagnostic { called <- struct{}{}; return nil }
	sendDidChange(t, s, uri, 2, `[{"text":"changed"}]`)
	done := diagnosticJobDone(s, uri)
	_, _ = s.handleDidClose(context.Background(), json.RawMessage(`{"textDocument":{"uri":"`+uri+`"}}`))
	waitDiagnosticTest(t, done)
	select {
	case <-called:
		t.Fatal("analyzed canceled debounced edit")
	default:
	}
}

func TestAsyncDiagnosticsPublishesZeroVersion(t *testing.T) {
	s, out := publishRecorder(t)
	s.diagnosticDelay = 0
	uri := "file:///zero.star"
	openDoc(s, uri, "x = 1")
	s.mu.Lock()
	s.documents[uri] = &Document{URI: uri, Version: 0, Content: "x = 1"}
	s.mu.Unlock()
	s.diagnosticAnalyzer = func(context.Context, string, string) []protocol.Diagnostic { return nil }
	_, err := s.handleDidSave(context.Background(), json.RawMessage(`{"textDocument":{"uri":"`+uri+`"}}`))
	if err != nil {
		t.Fatal(err)
	}
	waitDiagnosticTest(t, diagnosticJobDone(s, uri))
	messages := decodeResponses(t, out.String())
	if len(messages) != 1 {
		t.Fatalf("messages: %v", messages)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(messages[0]["params"], &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["version"]) != "0" {
		t.Fatalf("missing zero version: %s", messages[0]["params"])
	}
}

func TestDiagnosticsDoNotBlockReadLoop(t *testing.T) {
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	server := NewServer(nil)
	server.initialized = true
	server.diagnosticDelay = 0
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	server.diagnosticAnalyzer = func(context.Context, string, string) []protocol.Diagnostic { close(started); <-release; return nil }
	frames := make(responseFrames, 4)
	conn := NewConn(&mockConn{Reader: reader, Writer: frames}, server)
	server.SetConn(conn)
	done := make(chan error, 1)
	go func() { done <- conn.Run(context.Background()) }()
	if _, err := io.WriteString(writer, frame(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///test.star","version":1,"languageId":"starlark","text":"x = 1"}}}`)); err != nil {
		t.Fatal(err)
	}
	waitDiagnosticTest(t, started)
	if _, err := io.WriteString(writer, frame(`{"jsonrpc":"2.0","id":8,"method":"unknown"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-frames:
		responses := decodeResponses(t, frame)
		if len(responses) != 1 || string(responses[0]["id"]) != "8" {
			t.Fatalf("unexpected response: %v", responses)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("request blocked by diagnostics")
	}
	releaseOnce.Do(func() { close(release) })
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("connection did not close")
	}
}

func TestDidSaveDiagnosesOpenSnapshotRatherThanStaleSaveText(t *testing.T) {
	s, out := publishRecorder(t)
	s.diagnosticDelay = 0
	uri := "file:///save.star"
	openDoc(s, uri, "current")
	s.diagnosticAnalyzer = func(_ context.Context, _ string, content string) []protocol.Diagnostic {
		return []protocol.Diagnostic{{Message: content}}
	}
	_, err := s.handleDidSave(context.Background(), json.RawMessage(`{"textDocument":{"uri":"`+uri+`"},"text":"older"}`))
	if err != nil {
		t.Fatal(err)
	}
	waitDiagnosticTest(t, diagnosticJobDone(s, uri))
	messages := decodeResponses(t, out.String())
	if len(messages) != 1 {
		t.Fatalf("messages: %v", messages)
	}
	var params protocol.PublishDiagnosticsParams
	if err := json.Unmarshal(messages[0]["params"], &params); err != nil {
		t.Fatal(err)
	}
	if params.Version != 1 || len(params.Diagnostics) != 1 || params.Diagnostics[0].Message != "current" {
		t.Fatalf("stale save published: %+v", params)
	}
}

func TestDiagnosticsReopenCannotPublishOldSnapshot(t *testing.T) {
	s, out := publishRecorder(t)
	s.diagnosticDelay = 0
	uri := "file:///reopen.star"
	openDoc(s, uri, "initial")
	started := make(chan struct{})
	release, unblock := releaseChannel(t)
	s.diagnosticAnalyzer = func(_ context.Context, _ string, content string) []protocol.Diagnostic {
		if content == "old" {
			close(started)
			<-release
		}
		return []protocol.Diagnostic{{Message: content}}
	}
	sendDidChange(t, s, uri, 2, `[{"text":"old"}]`)
	oldDone := diagnosticJobDone(s, uri)
	waitDiagnosticTest(t, started)
	_, _ = s.handleDidClose(context.Background(), json.RawMessage(`{"textDocument":{"uri":"`+uri+`"}}`))
	_, err := s.handleDidOpen(context.Background(), json.RawMessage(`{"textDocument":{"uri":"`+uri+`","version":1,"languageId":"starlark","text":"new"}}`))
	if err != nil {
		t.Fatal(err)
	}
	newDone := diagnosticJobDone(s, uri)
	waitDiagnosticTest(t, newDone)
	unblock()
	waitDiagnosticTest(t, oldDone)
	messages := decodeResponses(t, out.String())
	if len(messages) != 2 {
		t.Fatalf("expected clear and new result: %v", messages)
	}
	var first, second protocol.PublishDiagnosticsParams
	if err := json.Unmarshal(messages[0]["params"], &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(messages[1]["params"], &second); err != nil {
		t.Fatal(err)
	}
	if len(first.Diagnostics) != 0 || second.Version != 1 || len(second.Diagnostics) != 1 || second.Diagnostics[0].Message != "new" {
		t.Fatalf("bad close/reopen results: %+v %+v", first, second)
	}
}

func TestAsyncDiagnosticsStopsOnConnectionCancellation(t *testing.T) {
	s, out := publishRecorder(t)
	s.diagnosticDelay = 0
	uri := "file:///cancel.star"
	openDoc(s, uri, "initial")
	started := make(chan struct{})
	release, unblock := releaseChannel(t)
	s.diagnosticAnalyzer = func(context.Context, string, string) []protocol.Diagnostic {
		close(started)
		<-release
		return []protocol.Diagnostic{{Message: "stale"}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := s.handleDidChange(ctx, json.RawMessage(`{"textDocument":{"uri":"`+uri+`","version":2},"contentChanges":[{"text":"changed"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	done := diagnosticJobDone(s, uri)
	waitDiagnosticTest(t, started)
	cancel()
	unblock()
	waitDiagnosticTest(t, done)
	if got := decodeResponses(t, out.String()); len(got) != 0 {
		t.Fatalf("publish after connection cancellation: %v", got)
	}
}

func TestComputeDiagnosticsOrderDeterministicAndSorted(t *testing.T) {
	s := NewServer(nil)
	uri := "file:///ws/defs.bzl"
	content := strings.Join([]string{
		`def f(a, b):`,
		`    x = unknown_two`,
		`    y = unknown_one`,
		`    return 1`,
		`z = unknown_top`,
	}, "\n") + "\n"

	first := s.computeDiagnostics(context.Background(), uri, content)
	if len(first) < 3 {
		t.Fatalf("expected at least 3 diagnostics, got %d: %+v", len(first), first)
	}
	for i := 1; i < len(first); i++ {
		prev, cur := first[i-1], first[i]
		if cur.Range.Start.Line < prev.Range.Start.Line ||
			(cur.Range.Start.Line == prev.Range.Start.Line && cur.Range.Start.Character < prev.Range.Start.Character) {
			t.Fatalf("diagnostics out of position order at %d: %+v before %+v", i, prev, cur)
		}
	}
	for run := range 20 {
		got := s.computeDiagnostics(context.Background(), uri, content)
		if len(got) != len(first) {
			t.Fatalf("run %d: len=%d, want %d", run, len(got), len(first))
		}
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d: got %+v, want %+v", run, got, first)
		}
	}
}
