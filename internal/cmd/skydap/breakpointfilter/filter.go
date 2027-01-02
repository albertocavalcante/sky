// Package breakpointfilter prepares DAP breakpoint replacements for a managed backend.
package breakpointfilter

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// Limit the total retained response data even when a client batches many
// logpoints in a single request and the daemon stops responding.
const maxPendingBytes = 4 << 20

type pending struct {
	size             int
	rejected         map[int]json.RawMessage
	total, forwarded int
}

// Filter tracks backend capabilities and rewritten breakpoint requests for one session.
// Client and Backend are safe to call concurrently. No method performs I/O.
type Filter struct {
	mu                  sync.Mutex
	supportsLogPoints   bool
	limit, pendingBytes int
	pending             map[int]pending
}

// New creates a filter with a maximum number of outstanding rewritten requests.
func New(limit int) *Filter { return &Filter{limit: limit, pending: make(map[int]pending)} }

func fields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("expected JSON object")
	}
	return m, nil
}

func str(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func boolean(raw json.RawMessage) bool {
	var value bool
	_ = json.Unmarshal(raw, &value)
	return value
}

// Client returns a payload to send to the backend. Errors mean it must not be sent.
func (f *Filter) Client(raw json.RawMessage) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	m, err := fields(raw)
	if err != nil {
		return nil, err
	}
	if str(m["type"]) != "request" || str(m["command"]) != "setBreakpoints" {
		return raw, nil
	}

	var seq int
	if err := json.Unmarshal(m["seq"], &seq); err != nil || seq <= 0 {
		return nil, errors.New("setBreakpoints requires a positive seq")
	}
	if _, exists := f.pending[seq]; exists {
		return nil, fmt.Errorf("duplicate pending request %d", seq)
	}
	if f.supportsLogPoints {
		return raw, nil
	}

	args, err := fields(m["arguments"])
	if err != nil {
		return nil, fmt.Errorf("setBreakpoints arguments: %w", err)
	}
	bpRaw, exists := args["breakpoints"]
	if !exists || string(bpRaw) == "null" {
		return raw, nil
	}
	var breakpoints []json.RawMessage
	if err := json.Unmarshal(bpRaw, &breakpoints); err != nil {
		return nil, fmt.Errorf("setBreakpoints breakpoints: %w", err)
	}

	kept := make([]json.RawMessage, 0, len(breakpoints))
	rejected := make(map[int]json.RawMessage)
	size := 0
	for i, bp := range breakpoints {
		b, err := fields(bp)
		if err != nil {
			return nil, fmt.Errorf("breakpoint %d: %w", i, err)
		}
		if _, ok := b["logMessage"]; !ok {
			kept = append(kept, bp)
			continue
		}
		result := map[string]json.RawMessage{
			"verified": json.RawMessage("false"),
			"message":  json.RawMessage(`"Buck2 did not advertise logpoint support. Use a line breakpoint to pause here."`),
		}
		if line, ok := b["line"]; ok {
			result["line"] = line
		}
		if column, ok := b["column"]; ok {
			result["column"] = column
		}
		rejected[i], err = json.Marshal(result)
		if err != nil {
			return nil, err
		}
		size += len(rejected[i])
		if size > maxPendingBytes-f.pendingBytes {
			return nil, errors.New("pending logpoint responses exceed session limit")
		}
	}

	if len(rejected) == 0 {
		return raw, nil
	}
	if len(f.pending) >= f.limit {
		return nil, errors.New("too many pending breakpoint replacements")
	}

	args["breakpoints"], err = json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	delete(args, "lines")
	m["arguments"], err = json.Marshal(args)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}

	f.pendingBytes += size
	f.pending[seq] = pending{
		size:      size,
		rejected:  rejected,
		total:     len(breakpoints),
		forwarded: len(kept),
	}
	return out, nil
}

// Backend returns a payload to send to the client. Errors mean it must not be sent.
func (f *Filter) Backend(raw json.RawMessage) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	m, err := fields(raw)
	if err != nil {
		return nil, err
	}

	typ, command := str(m["type"]), str(m["command"])
	if typ == "response" && command == "initialize" && boolean(m["success"]) {
		if body, e := fields(m["body"]); e == nil {
			f.supportsLogPoints = boolean(body["supportsLogPoints"])
		}
	}
	if typ == "event" && str(m["event"]) == "capabilities" {
		if body, e := fields(m["body"]); e == nil {
			if caps, e := fields(body["capabilities"]); e == nil {
				if v, ok := caps["supportsLogPoints"]; ok {
					f.supportsLogPoints = boolean(v)
				}
			}
		}
	}
	if typ != "response" || command != "setBreakpoints" {
		return raw, nil
	}

	var seq int
	if err := json.Unmarshal(m["request_seq"], &seq); err != nil {
		return raw, nil
	}
	p, ok := f.pending[seq]
	if !ok {
		return raw, nil
	}
	delete(f.pending, seq)
	f.pendingBytes -= p.size
	if !boolean(m["success"]) {
		return raw, nil
	}

	body, err := fields(m["body"])
	if err != nil {
		return nil, fmt.Errorf("setBreakpoints response body: %w", err)
	}
	var bps []json.RawMessage
	if err := json.Unmarshal(body["breakpoints"], &bps); err != nil {
		return nil, fmt.Errorf("setBreakpoints response breakpoints: %w", err)
	}
	if len(bps) != p.forwarded {
		return nil, fmt.Errorf("setBreakpoints returned %d breakpoints, expected %d", len(bps), p.forwarded)
	}

	combined := make([]json.RawMessage, p.total)
	j := 0
	for i := range combined {
		if rejected, ok := p.rejected[i]; ok {
			combined[i] = rejected
		} else {
			combined[i] = bps[j]
			j++
		}
	}

	body["breakpoints"], err = json.Marshal(combined)
	if err != nil {
		return nil, err
	}
	m["body"], err = json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return json.Marshal(m)
}
