package buck2trigger

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func client(t *testing.T, r *Readiness, seq int, command string) {
	t.Helper()
	raw := fmt.Appendf(nil, `{"type":"request","seq":%d,"command":%q}`, seq, command)
	if err := r.Client(raw); err != nil {
		t.Fatal(err)
	}
}

func response(t *testing.T, r *Readiness, seq int, command string, success bool, body string) bool {
	t.Helper()
	raw := fmt.Appendf(nil, `{"type":"response","request_seq":%d,"command":%q,"success":%t,"body":%s}`, seq, command, success, body)
	start, err := r.Backend(raw)
	if err != nil {
		t.Fatal(err)
	}
	return start
}

func TestReadinessOrders(t *testing.T) {
	const capabilities = `{"supportsConfigurationDoneRequest":true}`
	t.Run("direct", func(t *testing.T) {
		var r Readiness
		client(t, &r, 1, "initialize")
		if response(t, &r, 1, "initialize", true, capabilities) {
			t.Fatal("started early")
		}
		client(t, &r, 2, "attach")
		if response(t, &r, 2, "attach", true, `{}`) {
			t.Fatal("started early")
		}
		client(t, &r, 3, "setBreakpoints")
		if response(t, &r, 3, "setBreakpoints", true, `{}`) {
			t.Fatal("started early")
		}
		client(t, &r, 4, "configurationDone")
		if !response(t, &r, 4, "configurationDone", true, `{}`) {
			t.Fatal("did not start")
		}
		if response(t, &r, 4, "configurationDone", true, `{}`) {
			t.Fatal("started twice")
		}
	})
	t.Run("editor order and out-of-order replies", func(t *testing.T) {
		var r Readiness
		client(t, &r, 1, "initialize")
		if start, err := r.Backend(json.RawMessage(`{"type":"event","event":"initialized"}`)); start || err != nil {
			t.Fatalf("initialized event: %v %v", start, err)
		}
		if response(t, &r, 1, "initialize", true, capabilities) {
			t.Fatal("started early")
		}
		client(t, &r, 2, "setBreakpoints")
		client(t, &r, 3, "attach")
		client(t, &r, 4, "configurationDone")
		if response(t, &r, 4, "configurationDone", true, `{}`) {
			t.Fatal("started with requests outstanding")
		}
		if response(t, &r, 3, "attach", true, `{}`) {
			t.Fatal("started with breakpoint outstanding")
		}
		if !response(t, &r, 2, "setBreakpoints", true, `{}`) {
			t.Fatal("did not start after last matching response")
		}
	})
	t.Run("no breakpoints", func(t *testing.T) {
		var r Readiness
		for i, command := range []string{"initialize", "attach", "configurationDone"} {
			client(t, &r, i+1, command)
		}
		response(t, &r, 1, "initialize", true, capabilities)
		response(t, &r, 2, "attach", true, `{}`)
		if !response(t, &r, 3, "configurationDone", true, `{}`) {
			t.Fatal("did not start")
		}
	})
}

func TestFailureIsTerminal(t *testing.T) {
	for _, command := range []string{"initialize", "attach", "setBreakpoints", "configurationDone"} {
		t.Run(command, func(t *testing.T) {
			var r Readiness
			client(t, &r, 1, command)
			start, err := r.Backend(fmt.Appendf(nil, `{"type":"response","request_seq":1,"command":%q,"success":false,"message":"rejected"}`, command))
			if start || err == nil || !strings.Contains(err.Error(), "rejected") {
				t.Fatalf("failure: %v %v", start, err)
			}
			start, err = r.Backend(fmt.Appendf(nil, `{"type":"response","request_seq":1,"command":%q,"success":true}`, command))
			if start || err == nil {
				t.Fatalf("failure was not sticky: %v %v", start, err)
			}
		})
	}
}

func TestRejectsUnreliableState(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{"missing capability", `{"type":"response","request_seq":1,"command":"initialize","success":true,"body":{}}`},
		{"missing success", `{"type":"response","request_seq":1,"command":"initialize","body":{"supportsConfigurationDoneRequest":true}}`},
		{"wrong command", `{"type":"response","request_seq":1,"command":"attach","success":true}`},
		{"malformed", `{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Readiness
			client(t, &r, 1, "initialize")
			if start, err := r.Backend(json.RawMessage(tc.reply)); start || err == nil {
				t.Fatalf("got %v %v", start, err)
			}
		})
	}
	t.Run("unknown and stale response", func(t *testing.T) {
		var r Readiness
		client(t, &r, 1, "initialize")
		if response(t, &r, 99, "initialize", true, `{"supportsConfigurationDoneRequest":true}`) {
			t.Fatal("unknown response started")
		}
		response(t, &r, 1, "initialize", true, `{"supportsConfigurationDoneRequest":true}`)
		if response(t, &r, 1, "initialize", true, `{"supportsConfigurationDoneRequest":true}`) {
			t.Fatal("stale response started")
		}
		client(t, &r, 2, "attach")
		client(t, &r, 3, "configurationDone")
		response(t, &r, 3, "configurationDone", true, `{}`)
		if !response(t, &r, 2, "attach", true, `{}`) {
			t.Fatal("did not wait for matching attach")
		}
	})
	t.Run("duplicate request sequence", func(t *testing.T) {
		var r Readiness
		client(t, &r, 1, "initialize")
		if err := r.Client(json.RawMessage(`{"type":"request","seq":1,"command":"attach"}`)); err == nil {
			t.Fatal("accepted duplicate sequence")
		}
	})
	t.Run("multiple breakpoints wait for all", func(t *testing.T) {
		var r Readiness
		for i, command := range []string{"initialize", "attach", "setBreakpoints", "setBreakpoints", "configurationDone"} {
			client(t, &r, i+1, command)
		}
		response(t, &r, 1, "initialize", true, `{"supportsConfigurationDoneRequest":true}`)
		response(t, &r, 2, "attach", true, `{}`)
		response(t, &r, 3, "setBreakpoints", true, `{}`)
		if response(t, &r, 5, "configurationDone", true, `{}`) {
			t.Fatal("started with second breakpoint pending")
		}
		if !response(t, &r, 4, "setBreakpoints", true, `{}`) {
			t.Fatal("did not start")
		}
	})
}

func TestDisconnectBeforeAndAfterStart(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		backend   bool
	}{
		{"disconnect", `{"type":"request","seq":10,"command":"disconnect"}`, false},
		{"terminate", `{"type":"request","seq":10,"command":"terminate"}`, false},
		{"terminated", `{"type":"event","event":"terminated"}`, true},
		{"exited", `{"type":"event","event":"exited"}`, true},
	} {
		for _, started := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/started=%t", tc.name, started), func(t *testing.T) {
				var r Readiness
				if started {
					for i, c := range []string{"initialize", "attach", "configurationDone"} {
						client(t, &r, i+1, c)
					}
					response(t, &r, 1, "initialize", true, `{"supportsConfigurationDoneRequest":true}`)
					response(t, &r, 2, "attach", true, `{}`)
					if !response(t, &r, 3, "configurationDone", true, `{}`) {
						t.Fatal("not started")
					}
				}
				var err error
				if tc.backend {
					_, err = r.Backend(json.RawMessage(tc.raw))
				} else {
					err = r.Client(json.RawMessage(tc.raw))
				}
				if !errors.Is(err, ErrDisconnected) {
					t.Fatalf("got %v", err)
				}
				if start, err := r.Backend(json.RawMessage(`{"type":"event","event":"initialized"}`)); start || !errors.Is(err, ErrDisconnected) {
					t.Fatalf("not sticky: %v %v", start, err)
				}
			})
		}
	}
}

func TestConcurrentObservation(t *testing.T) {
	var r Readiness
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 100 {
				if start, err := r.Backend(json.RawMessage(`{"type":"event","event":"initialized"}`)); start || err != nil {
					t.Errorf("got %v %v", start, err)
				}
			}
		})
	}
	wg.Wait()
}

func TestRepeatedRequestAndPostStartFailure(t *testing.T) {
	t.Run("repeated initialize fails closed", func(t *testing.T) {
		var r Readiness
		client(t, &r, 1, "initialize")
		if err := r.Client(json.RawMessage(`{"type":"request","seq":2,"command":"initialize"}`)); err == nil {
			t.Fatal("accepted repeated initialize")
		}
	})
	t.Run("unrelated errors do not cancel started trigger", func(t *testing.T) {
		var r Readiness
		for i, command := range []string{"initialize", "attach", "configurationDone"} {
			client(t, &r, i+1, command)
		}
		response(t, &r, 1, "initialize", true, `{"supportsConfigurationDoneRequest":true}`)
		response(t, &r, 2, "attach", true, `{}`)
		if !response(t, &r, 3, "configurationDone", true, `{}`) {
			t.Fatal("did not start")
		}
		if start, err := r.Backend(json.RawMessage(`{"type":"response","request_seq":3,"command":"configurationDone","success":false}`)); start || err != nil {
			t.Fatalf("post-start response: %v %v", start, err)
		}
		if err := r.Client(json.RawMessage(`{`)); err != nil {
			t.Fatalf("post-start malformed message: %v", err)
		}
	})
}

func TestRequestLimitFailsClosed(t *testing.T) {
	var r Readiness
	for i := 1; i <= maxRequests; i++ {
		client(t, &r, i, "setBreakpoints")
	}
	err := r.Client(fmt.Appendf(nil, `{"type":"request","seq":%d,"command":"setBreakpoints"}`, maxRequests+1))
	if err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("limit: %v", err)
	}
	if start, err := r.Backend(json.RawMessage(`{"type":"response","request_seq":1,"command":"setBreakpoints","success":true}`)); start || err == nil {
		t.Fatalf("limit was not terminal: %v %v", start, err)
	}
}

func TestObserveStopOnlyAfterConfiguration(t *testing.T) {
	var r Readiness
	event := json.RawMessage(`{"type":"event","event":"stopped"}`)
	_, _ = r.Backend(event)
	client(t, &r, 1, "initialize")
	response(t, &r, 1, "initialize", true, `{"supportsConfigurationDoneRequest":true}`)
	client(t, &r, 2, "attach")
	response(t, &r, 2, "attach", true, `{}`)
	client(t, &r, 3, "configurationDone")
	if !response(t, &r, 3, "configurationDone", true, `{}`) || r.SawStop() {
		t.Fatal("credited a stop before readiness")
	}
	_, _ = r.Backend(event)
	if !r.SawStop() {
		t.Fatal("missed a stop")
	}
}
