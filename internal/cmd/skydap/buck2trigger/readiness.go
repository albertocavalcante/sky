// Package buck2trigger tracks whether a managed Buck2 trigger may start.
package buck2trigger

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// ErrDisconnected signals that the managed session ended and its child must stop.
var ErrDisconnected = errors.New("DAP session disconnected")

// Limit retained request sequences before the managed trigger starts.
const maxRequests = 1024

// Readiness observes DAP messages without changing or forwarding them. Its zero
// value is ready for use. Callers must forward messages even when observation
// returns an error. An error is a terminal reason not to start the trigger.
// Calls are synchronized, but callers must preserve the order of messages on
// each DAP stream when delivering them.
type Readiness struct {
	mu sync.Mutex

	requests map[int64]string
	seen     map[int64]struct{}
	issued   map[string]bool
	accepted map[string]bool
	started  bool
	sawStop  bool
	failure  error
}

type message struct {
	Type       string          `json:"type"`
	Seq        int64           `json:"seq"`
	RequestSeq int64           `json:"request_seq"`
	Command    string          `json:"command"`
	Event      string          `json:"event"`
	Success    *bool           `json:"success"`
	Message    string          `json:"message"`
	Body       json.RawMessage `json:"body"`
}

// Client observes a client-to-backend message.
func (r *Readiness) Client(raw json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	var msg message
	if err := json.Unmarshal(raw, &msg); err != nil {
		if r.failure != nil {
			return r.failure
		}
		if r.started {
			return nil
		}
		return r.fail(fmt.Errorf("invalid client DAP message: %w", err))
	}

	if msg.Type == "request" && (msg.Command == "disconnect" || msg.Command == "terminate") {
		return r.fail(fmt.Errorf("%w: client requested %s", ErrDisconnected, msg.Command))
	}
	if r.failure != nil {
		return r.failure
	}
	if msg.Type != "request" {
		return nil
	}
	if r.started {
		return nil
	}

	switch msg.Command {
	case "initialize", "attach", "setBreakpoints", "configurationDone":
	default:
		return nil
	}
	if msg.Seq <= 0 {
		return r.fail(fmt.Errorf("%s request has invalid sequence", msg.Command))
	}

	if r.seen == nil {
		r.seen = make(map[int64]struct{})
		r.requests = make(map[int64]string)
		r.issued = make(map[string]bool)
		r.accepted = make(map[string]bool)
	}
	if _, exists := r.seen[msg.Seq]; exists {
		return r.fail(fmt.Errorf("duplicate DAP request sequence %d", msg.Seq))
	}
	if len(r.seen) >= maxRequests {
		return r.fail(fmt.Errorf("too many DAP requests before trigger (limit %d)", maxRequests))
	}
	if msg.Command != "setBreakpoints" && r.issued[msg.Command] {
		return r.fail(fmt.Errorf("repeated %s request", msg.Command))
	}

	r.seen[msg.Seq] = struct{}{}
	r.issued[msg.Command] = true
	r.requests[msg.Seq] = msg.Command
	return nil
}

// Backend observes a backend-to-client message. It returns start exactly once,
// after every relevant request has received its matching successful response.
func (r *Readiness) Backend(raw json.RawMessage) (start bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var msg message
	if err := json.Unmarshal(raw, &msg); err != nil {
		if r.failure != nil {
			return false, r.failure
		}
		if r.started {
			return false, nil
		}
		return false, r.fail(fmt.Errorf("invalid backend DAP message: %w", err))
	}

	if r.started && msg.Type == "event" && msg.Event == "stopped" {
		r.sawStop = true
	}
	if msg.Type == "event" && (msg.Event == "terminated" || msg.Event == "exited") {
		return false, r.fail(fmt.Errorf("%w: backend sent %s", ErrDisconnected, msg.Event))
	}
	if r.failure != nil {
		return false, r.failure
	}
	if msg.Type != "response" || r.started {
		return false, nil
	}

	command, ok := r.requests[msg.RequestSeq]
	if !ok {
		// Unknown and already-consumed responses cannot authorize a trigger.
		return false, nil
	}
	if msg.Command != command {
		return false, r.fail(fmt.Errorf("DAP response %d names %q, expected %q", msg.RequestSeq, msg.Command, command))
	}
	if msg.Success == nil || !*msg.Success {
		if msg.Message != "" {
			return false, r.fail(fmt.Errorf("%s failed: %s", command, msg.Message))
		}
		return false, r.fail(fmt.Errorf("%s failed or omitted success", command))
	}
	if command == "initialize" {
		var body struct {
			SupportsConfigurationDone bool `json:"supportsConfigurationDoneRequest"`
		}
		if err := json.Unmarshal(msg.Body, &body); err != nil || !body.SupportsConfigurationDone {
			return false, r.fail(errors.New("backend did not advertise supportsConfigurationDoneRequest"))
		}
	}

	delete(r.requests, msg.RequestSeq)
	r.accepted[command] = true
	readyToTrigger := len(r.requests) == 0 &&
		r.accepted["initialize"] &&
		r.accepted["attach"] &&
		r.accepted["configurationDone"]
	if readyToTrigger {
		r.started = true
		return true, nil
	}
	return false, nil
}

func (r *Readiness) fail(err error) error {
	r.failure = err
	return err
}

// SawStop reports any stopped event seen since readiness. The daemon can
// serve other commands, so a stop cannot be attributed to our target.
func (r *Readiness) SawStop() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sawStop
}
