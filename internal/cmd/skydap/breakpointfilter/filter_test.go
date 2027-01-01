package breakpointfilter

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
)

func object(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMixedReplacementAndResponse(t *testing.T) {
	f := New(4)
	request := json.RawMessage(`{"seq":17,"type":"request","command":"setBreakpoints","arguments":{"source":{"path":"/x"},"breakpoints":[{"line":1,"logMessage":"x"},{"line":2,"custom":true},{"line":3,"logMessage":"y"}],"lines":[1,2,3],"extra":42},"custom":"keep"}`)
	out, err := f.Client(request)
	if err != nil {
		t.Fatal(err)
	}
	msg := object(t, out)
	args := msg["arguments"].(map[string]any)
	if len(args["breakpoints"].([]any)) != 1 || args["lines"] != nil || args["extra"] != float64(42) || msg["custom"] != "keep" {
		t.Fatalf("request: %s", out)
	}
	response := json.RawMessage(`{"seq":22,"type":"response","request_seq":17,"command":"setBreakpoints","success":true,"body":{"breakpoints":[{"verified":true,"line":2,"custom":5}],"other":9},"extra":8}`)
	out, err = f.Backend(response)
	if err != nil {
		t.Fatal(err)
	}
	msg = object(t, out)
	body := msg["body"].(map[string]any)
	bps := body["breakpoints"].([]any)
	if len(bps) != 3 || bps[0].(map[string]any)["verified"] != false || bps[1].(map[string]any)["custom"] != float64(5) || bps[2].(map[string]any)["verified"] != false || body["other"] != float64(9) || msg["request_seq"] != float64(17) {
		t.Fatalf("response: %s", out)
	}
}

func TestClearsAndErrors(t *testing.T) {
	f := New(1)
	out, err := f.Client(json.RawMessage(`{"seq":1,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":3,"logMessage":"x"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(object(t, out)["arguments"].(map[string]any)["breakpoints"].([]any)) != 0 {
		t.Fatalf("clear: %s", out)
	}
	if _, err = f.Client(json.RawMessage(`{"seq":2,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":2,"logMessage":"x"}]}}`)); err == nil {
		t.Fatal("expected pending limit")
	}
	failure := json.RawMessage(`{"type":"response","command":"setBreakpoints","request_seq":1,"success":false,"message":"daemon failure","body":{"error":{"id":3}}}`)
	out, err = f.Backend(failure)
	if err != nil || string(out) != string(failure) {
		t.Fatalf("failure changed: %s, %v", out, err)
	}
	if _, err = f.Client(json.RawMessage(`{"seq":2,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":2,"logMessage":"x"}]}}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSupportedAndUnknownMessages(t *testing.T) {
	f := New(3)
	init := json.RawMessage(`{"type":"response","command":"initialize","success":true,"body":{"supportsLogPoints":true}}`)
	if _, err := f.Backend(init); err != nil {
		t.Fatal(err)
	}
	req := json.RawMessage(`{"seq":3,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":1,"logMessage":"x"}],"lines":[1]}}`)
	out, err := f.Client(req)
	if err != nil || string(out) != string(req) {
		t.Fatalf("supported changed: %s %v", out, err)
	}
	event := json.RawMessage(`{"type":"event","event":"capabilities","body":{"capabilities":{"supportsLogPoints":false}}}`)
	if _, err = f.Backend(event); err != nil {
		t.Fatal(err)
	}
	out, err = f.Client(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(object(t, out)["arguments"].(map[string]any)["breakpoints"].([]any)) != 0 {
		t.Fatalf("unsupported: %s", out)
	}
}

func TestResponsesCorrelateOutOfOrder(t *testing.T) {
	f := New(3)
	for _, req := range []string{
		`{"seq":1,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":1,"logMessage":"x"},{"line":2}]}}`,
		`{"seq":2,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":3},{"line":4,"logMessage":"x"}]}}`,
	} {
		if _, err := f.Client(json.RawMessage(req)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		response      string
		rejectedIndex int
		acceptedLine  float64
	}{
		{`{"type":"response","command":"setBreakpoints","request_seq":2,"success":true,"body":{"breakpoints":[{"verified":true,"line":3}]}}`, 1, 3},
		{`{"type":"response","command":"setBreakpoints","request_seq":1,"success":true,"body":{"breakpoints":[{"verified":true,"line":2}]}}`, 0, 2},
	} {
		out, err := f.Backend(json.RawMessage(tc.response))
		if err != nil {
			t.Fatal(err)
		}
		bps := object(t, out)["body"].(map[string]any)["breakpoints"].([]any)
		if bps[tc.rejectedIndex].(map[string]any)["verified"] != false || bps[1-tc.rejectedIndex].(map[string]any)["line"] != tc.acceptedLine {
			t.Fatalf("response: %s", out)
		}
	}
}

func TestMalformedResponseReleasesPending(t *testing.T) {
	f := New(1)
	req := json.RawMessage(`{"seq":1,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":1,"logMessage":"x"},{"line":2}]}}`)
	if _, err := f.Client(req); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Backend(json.RawMessage(`{"type":"response","command":"setBreakpoints","request_seq":1,"success":true,"body":{"breakpoints":[]}}`)); err == nil {
		t.Fatal("expected response count error")
	}
	if _, err := f.Client(req); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentCallbacks(t *testing.T) {
	f := New(128)
	var wg sync.WaitGroup
	for i := 1; i <= 64; i++ {
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			req := json.RawMessage(fmt.Sprintf(`{"seq":%d,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":1,"logMessage":"x"}]}}`, seq))
			if _, err := f.Client(req); err != nil {
				t.Errorf("client: %v", err)
				return
			}
			resp := json.RawMessage(fmt.Sprintf(`{"type":"response","command":"setBreakpoints","request_seq":%d,"success":true,"body":{"breakpoints":[]}}`, seq))
			if _, err := f.Backend(resp); err != nil {
				t.Errorf("backend: %v", err)
			}
		}(i)
	}
	wg.Wait()
}

func TestPendingByteLimit(t *testing.T) {
	f := New(2)
	req := json.RawMessage(`{"seq":1,"type":"request","command":"setBreakpoints","arguments":{"breakpoints":[{"line":3,"logMessage":"x"}]}}`)
	f.pendingBytes = maxPendingBytes
	if _, err := f.Client(req); err == nil || len(f.pending) != 0 {
		t.Fatal("oversized request was retained")
	}
	f.pendingBytes = 0
	if _, err := f.Client(req); err != nil || f.pendingBytes == 0 {
		t.Fatalf("replacement missing: %v", err)
	}
	if _, err := f.Backend(json.RawMessage(`{"type":"response","command":"setBreakpoints","request_seq":1,"success":false}`)); err != nil || f.pendingBytes != 0 {
		t.Fatalf("response did not release budget: %v", err)
	}
}
