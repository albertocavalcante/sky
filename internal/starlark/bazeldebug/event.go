package bazeldebug

import (
	"fmt"
	"math"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// The byte limit alone would allow millions of empty values in one response.
// Share the allocation budget across all frames, scopes and values of an event.
const maxEventMessages = 1 << 16

type decoder struct {
	err      error
	messages int
}

type field struct {
	*decoder
	number protowire.Number
	typ    protowire.Type
	data   []byte
}

// fields validates every field, including extensions we do not interpret.
// The schema has fixed nesting depth. Only known submessages recurse.
func (d *decoder) fields(b []byte, visit func(field)) {
	for len(b) > 0 && d.err == nil {
		n, typ, k := protowire.ConsumeTag(b)
		if k < 0 || !n.IsValid() {
			d.err = fmt.Errorf("%w: invalid field tag", ErrMalformedMessage)
			return
		}
		b = b[k:]
		size := protowire.ConsumeFieldValue(n, typ, b)
		if size < 0 {
			d.err = fmt.Errorf("%w: field %d: %v", ErrMalformedMessage, n, protowire.ParseError(size))
			return
		}
		visit(field{decoder: d, number: n, typ: typ, data: b[:size]})
		b = b[size:]
	}
}

func (f field) integer() uint64 {
	if f.typ != protowire.VarintType {
		f.err = fmt.Errorf("%w: expected varint in field %d", ErrMalformedMessage, f.number)
		return 0
	}
	n, _ := protowire.ConsumeVarint(f.data)
	return n
}

func (f field) coordinate() uint32 {
	n := f.integer()
	if n > math.MaxUint32 {
		f.err = fmt.Errorf("%w: coordinate out of range", ErrMalformedMessage)
		return 0
	}
	return uint32(n)
}

func (f field) bytes() []byte {
	if f.typ != protowire.BytesType {
		f.err = fmt.Errorf("%w: expected bytes in field %d", ErrMalformedMessage, f.number)
		return nil
	}
	b, _ := protowire.ConsumeBytes(f.data)
	return b
}

func (f field) text() string {
	b := f.bytes()
	if !utf8.Valid(b) {
		f.err = fmt.Errorf("%w: invalid UTF-8 in field %d", ErrMalformedMessage, f.number)
		return ""
	}
	return string(b)
}

func message[T any](f field, visit func(*T, field)) *T {
	f.messages++
	if f.messages > maxEventMessages {
		f.err = fmt.Errorf("%w: too many nested messages", ErrMalformedMessage)
		return new(T)
	}
	v := new(T)
	f.fields(f.bytes(), func(part field) { visit(v, part) })
	return v
}

// UnmarshalDebugEvent decodes one unframed DebugEvent. Reject ambiguous
// envelopes to avoid acknowledging a different operation by mistake.
func UnmarshalDebugEvent(b []byte) (*DebugEvent, error) {
	if len(b) > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	var d decoder
	var ev DebugEvent
	var unknown protowire.Number
	var seqSeen bool
	d.fields(b, func(f field) {
		switch f.number {
		case 1:
			if seqSeen {
				d.err = fmt.Errorf("%w: duplicate sequence number", ErrMalformedMessage)
				return
			}
			seqSeen = true
			ev.SequenceNumber = int64(f.integer())
			return
		case FieldError, FieldSetBreakpoints, FieldContinueExecution, FieldEvaluate, FieldListFrames, FieldStartDebugging, FieldPauseThread, FieldGetChildren, FieldThreadPaused, FieldThreadContinued:
			if ev.PayloadField != 0 {
				d.err = fmt.Errorf("%w: multiple payloads", ErrMalformedMessage)
				return
			}
			ev.PayloadField = f.number
			decodePayload(&ev, f)
		default:
			if f.typ == protowire.BytesType || f.number >= FieldError {
				unknown = f.number
			}
		}
	})
	if d.err != nil {
		return nil, d.err
	}
	if ev.PayloadField == 0 {
		return nil, &UnknownEventPayloadError{SequenceNumber: ev.SequenceNumber, FieldNumber: unknown}
	}
	return &ev, nil
}

func decodePayload(ev *DebugEvent, f field) {
	switch f.number {
	case FieldError:
		ev.Error = message(f, decodeError)
	case FieldEvaluate:
		ev.Evaluate = message(f, func(v *EvaluateResponse, p field) {
			if p.number == 1 {
				v.Result = message(p, decodeValue)
			}
		})
	case FieldListFrames:
		ev.ListFrames = message(f, func(v *ListFramesResponse, p field) {
			if p.number == 1 {
				v.Frames = append(v.Frames, *message(p, decodeFrame))
			}
		})
	case FieldGetChildren:
		ev.GetChildren = message(f, func(v *GetChildrenResponse, p field) {
			if p.number == 1 {
				v.Children = append(v.Children, *message(p, decodeValue))
			}
		})
	case FieldThreadPaused:
		ev.ThreadPaused = message(f, func(v *ThreadPausedEvent, p field) {
			if p.number == 1 {
				v.Thread = message(p, decodeThread)
			}
		})
	case FieldThreadContinued:
		ev.ThreadContinued = message(f, func(v *ThreadContinuedEvent, p field) {
			if p.number == 1 {
				v.ThreadID = int64(p.integer())
			}
		})
	default:
		// Empty acknowledgements may acquire additional fields in later versions.
		f.fields(f.bytes(), func(field) {})
		switch f.number {
		case FieldSetBreakpoints:
			ev.SetBreakpoints = &SetBreakpointsResponse{}
		case FieldContinueExecution:
			ev.ContinueExecution = &ContinueExecutionResponse{}
		case FieldStartDebugging:
			ev.StartDebugging = &StartDebuggingResponse{}
		case FieldPauseThread:
			ev.PauseThread = &PauseThreadResponse{}
		}
	}
}

func decodeLocation(l *ProtoLocation, f field) {
	switch f.number {
	case 1:
		l.Path = f.text()
	case 2:
		l.LineNumber = f.coordinate()
	case 3:
		l.ColumnNumber = f.coordinate()
	}
}

func decodeError(e *ProtoError, f field) {
	if f.number == 1 {
		e.Message = f.text()
	}
}

func decodeValue(v *ProtoValue, f field) {
	switch f.number {
	case 1:
		v.Label = f.text()
	case 2:
		v.Description = f.text()
	case 3:
		v.Type = f.text()
	case 4:
		v.HasChildren = f.integer() != 0
	case 5:
		v.ID = int64(f.integer())
	}
}

func decodeScope(s *ProtoScope, f field) {
	switch f.number {
	case 1:
		s.Name = f.text()
	case 2:
		s.Bindings = append(s.Bindings, *message(f, decodeValue))
	}
}

func decodeFrame(fr *ProtoFrame, f field) {
	switch f.number {
	case 1:
		fr.FunctionName = f.text()
	case 2:
		fr.Scopes = append(fr.Scopes, *message(f, decodeScope))
	case 3:
		fr.Location = message(f, decodeLocation)
	}
}

func decodeThread(t *ProtoPausedThread, f field) {
	switch f.number {
	case 1:
		t.ID = int64(f.integer())
	case 2:
		t.Name = f.text()
	case 3:
		t.PauseReason = PauseReason(f.integer())
	case 4:
		t.Location = message(f, decodeLocation)
	case 5:
		t.ConditionalBreakpointError = message(f, decodeError)
	}
}
