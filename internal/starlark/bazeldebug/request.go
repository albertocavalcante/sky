package bazeldebug

import (
	"fmt"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// MarshalDebugRequest encodes a DebugRequest into protobuf wire format.
func MarshalDebugRequest(req *DebugRequest) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil DebugRequest", ErrMalformedMessage)
	}
	var b []byte
	if req.SequenceNumber != 0 {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(req.SequenceNumber))
	}

	payloadCount := 0
	if req.SetBreakpoints != nil {
		payloadCount++
		sub, err := marshalSetBreakpointsRequest(req.SetBreakpoints)
		if err != nil {
			return nil, err
		}
		b = appendBytesField(b, FieldSetBreakpoints, sub)
	}
	if req.ContinueExecution != nil {
		payloadCount++
		sub := marshalContinueExecutionRequest(req.ContinueExecution)
		b = appendBytesField(b, FieldContinueExecution, sub)
	}
	if req.Evaluate != nil {
		payloadCount++
		if !utf8.ValidString(req.Evaluate.Statement) {
			return nil, fmt.Errorf("%w: invalid statement encoding", ErrMalformedMessage)
		}
		if len(req.Evaluate.Statement) > MaxFrameBytes {
			return nil, ErrFrameTooLarge
		}
		sub := marshalEvaluateRequest(req.Evaluate)
		b = appendBytesField(b, FieldEvaluate, sub)
	}
	if req.ListFrames != nil {
		payloadCount++
		sub := marshalListFramesRequest(req.ListFrames)
		b = appendBytesField(b, FieldListFrames, sub)
	}
	if req.StartDebugging != nil {
		payloadCount++
		b = appendBytesField(b, FieldStartDebugging, nil)
	}
	if req.PauseThread != nil {
		payloadCount++
		sub := marshalPauseThreadRequest(req.PauseThread)
		b = appendBytesField(b, FieldPauseThread, sub)
	}
	if req.GetChildren != nil {
		payloadCount++
		sub := marshalGetChildrenRequest(req.GetChildren)
		b = appendBytesField(b, FieldGetChildren, sub)
	}
	if payloadCount != 1 {
		return nil, fmt.Errorf("%w: DebugRequest must specify exactly one payload (got %d)", ErrMalformedMessage, payloadCount)
	}
	if len(b) > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	return b, nil
}

func appendBytesField(b []byte, num protowire.Number, data []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, data)
}

func appendStringField(b []byte, num protowire.Number, s string) []byte {
	if s == "" {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func appendVarintField(b []byte, num protowire.Number, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

func marshalSetBreakpointsRequest(r *SetBreakpointsRequest) ([]byte, error) {
	var b []byte
	for _, bp := range r.Breakpoints {
		path := ""
		if bp.Location != nil {
			path = bp.Location.Path
		}
		if len(path) > MaxFrameBytes-len(b) || len(bp.Expression) > MaxFrameBytes-len(b)-len(path) {
			return nil, ErrFrameTooLarge
		}
		if !utf8.ValidString(path) || !utf8.ValidString(bp.Expression) {
			return nil, fmt.Errorf("%w: invalid breakpoint encoding", ErrMalformedMessage)
		}
		b = appendBytesField(b, 1, marshalProtoBreakpoint(&bp))
	}
	return b, nil
}

func marshalContinueExecutionRequest(r *ContinueExecutionRequest) []byte {
	var b []byte
	b = appendVarintField(b, 1, uint64(r.ThreadID))
	b = appendVarintField(b, 2, uint64(r.Stepping))
	return b
}

func marshalEvaluateRequest(r *EvaluateRequest) []byte {
	var b []byte
	b = appendVarintField(b, 1, uint64(r.ThreadID))
	b = appendStringField(b, 2, r.Statement)
	return b
}

func marshalListFramesRequest(r *ListFramesRequest) []byte {
	var b []byte
	b = appendVarintField(b, 1, uint64(r.ThreadID))
	return b
}

func marshalPauseThreadRequest(r *PauseThreadRequest) []byte {
	var b []byte
	b = appendVarintField(b, 1, uint64(r.ThreadID))
	return b
}

func marshalGetChildrenRequest(r *GetChildrenRequest) []byte {
	var b []byte
	b = appendVarintField(b, 1, uint64(r.ThreadID))
	b = appendVarintField(b, 2, uint64(r.ValueID))
	return b
}

func marshalProtoLocation(l *ProtoLocation) []byte {
	var b []byte
	b = appendStringField(b, 1, l.Path)
	b = appendVarintField(b, 2, uint64(l.LineNumber))
	b = appendVarintField(b, 3, uint64(l.ColumnNumber))
	return b
}

func marshalProtoBreakpoint(bp *ProtoBreakpoint) []byte {
	var b []byte
	if bp.Location != nil {
		b = appendBytesField(b, 1, marshalProtoLocation(bp.Location))
	}
	b = appendStringField(b, 2, bp.Expression)
	return b
}
