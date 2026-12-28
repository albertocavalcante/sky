package bazeldebug

import (
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// UnmarshalDebugRequest reads the adapter's requests for the fake Bazel server.
// Keep this direction of the protocol out of the production client.
func UnmarshalDebugRequest(raw []byte) (*DebugRequest, error) {
	var d decoder
	var req DebugRequest
	var payload bool
	d.fields(raw, func(f field) {
		if f.number == 1 {
			req.SequenceNumber = int64(f.integer())
			return
		}
		if payload {
			d.err = fmt.Errorf("%w: multiple request payloads", ErrMalformedMessage)
			return
		}
		payload = true
		switch f.number {
		case FieldSetBreakpoints:
			req.SetBreakpoints = message(f, func(v *SetBreakpointsRequest, p field) {
				if p.number == 1 {
					v.Breakpoints = append(v.Breakpoints, *message(p, decodeBreakpoint))
				}
			})
		default:
			d.err = fmt.Errorf("%w: unknown request field %d", ErrMalformedMessage, f.number)
		}
	})
	if d.err != nil {
		return nil, d.err
	}
	if !payload {
		return nil, fmt.Errorf("%w: missing request payload", ErrMalformedMessage)
	}
	return &req, nil
}

func decodeBreakpoint(bp *ProtoBreakpoint, f field) {
	switch f.number {
	case 1:
		bp.Location = message(f, decodeLocation)
	case 2:
		bp.Expression = f.text()
	}
}

// MarshalDebugEvent encodes one reply or notification from the fake server.
func MarshalDebugEvent(ev *DebugEvent) ([]byte, error) {
	if ev == nil {
		return nil, fmt.Errorf("%w: nil DebugEvent", ErrMalformedMessage)
	}
	b := appendVarintField(nil, 1, uint64(ev.SequenceNumber))
	count := 0
	add := func(n protowire.Number, payload []byte) {
		count++
		b = appendBytesField(b, n, payload)
	}
	if ev.Error != nil {
		add(FieldError, appendStringField(nil, 1, ev.Error.Message))
	}
	if ev.SetBreakpoints != nil {
		add(FieldSetBreakpoints, nil)
	}
	if count != 1 {
		return nil, fmt.Errorf("%w: expected one event payload, got %d", ErrMalformedMessage, count)
	}
	return b, nil
}
