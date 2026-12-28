package bazeldebug_test

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/bazeldebug"
	"google.golang.org/protobuf/encoding/protowire"
)

// The expected bytes were encoded with protoc 36.2 using the schema linked
// in proto.go. Neither direction uses this package as its own reference.
func TestRequestsAgainstBazelSchema(t *testing.T) {
	reqs := []*bazeldebug.DebugRequest{
		{
			SequenceNumber: 1,
			SetBreakpoints: &bazeldebug.SetBreakpointsRequest{
				Breakpoints: []bazeldebug.ProtoBreakpoint{
					{
						Location:   &bazeldebug.ProtoLocation{Path: "/ws/f.bzl", LineNumber: 16, ColumnNumber: 1},
						Expression: "x == 1",
					},
				},
			},
		},
		{SequenceNumber: 2, ContinueExecution: &bazeldebug.ContinueExecutionRequest{ThreadID: 241, Stepping: bazeldebug.SteppingOver}},
		{SequenceNumber: 3, Evaluate: &bazeldebug.EvaluateRequest{ThreadID: 241, Statement: "1 + 2"}},
		{SequenceNumber: 4, ListFrames: &bazeldebug.ListFramesRequest{ThreadID: 241}},
		{SequenceNumber: 5, StartDebugging: &bazeldebug.StartDebuggingRequest{}},
		{SequenceNumber: 6, PauseThread: &bazeldebug.PauseThreadRequest{ThreadID: 0}},
		{SequenceNumber: 7, GetChildren: &bazeldebug.GetChildrenRequest{ThreadID: 241, ValueID: 6}},
	}

	want := []string{
		"0801aa061b0a190a0f0a092f77732f662e627a6c10101801120678203d3d2031",
		"0802b2060508f1011002",
		"0803ba060a08f101120531202b2032",
		"0804c2060308f101",
		"0805ca0600",
		"0806d20600",
		"0807da060508f1011006",
	}
	for i, req := range reqs {
		b, err := bazeldebug.MarshalDebugRequest(req)
		if err != nil || hex.EncodeToString(b) != want[i] {
			t.Errorf("request %d: got %x, %v, want %s", i, b, err, want[i])
		}
	}
}

func TestEventsAgainstBazelSchema(t *testing.T) {
	largeTID := int64(1<<60) + 42
	evs := []*bazeldebug.DebugEvent{
		{SequenceNumber: 1, PayloadField: bazeldebug.FieldError, Error: &bazeldebug.ProtoError{Message: "boom"}},
		{SequenceNumber: 2, PayloadField: bazeldebug.FieldSetBreakpoints, SetBreakpoints: &bazeldebug.SetBreakpointsResponse{}},
		{SequenceNumber: 3, PayloadField: bazeldebug.FieldContinueExecution, ContinueExecution: &bazeldebug.ContinueExecutionResponse{}},
		{SequenceNumber: 4, PayloadField: bazeldebug.FieldEvaluate, Evaluate: &bazeldebug.EvaluateResponse{Result: &bazeldebug.ProtoValue{Label: "r", Description: "3", Type: "int", HasChildren: false, ID: 9}}},
		{SequenceNumber: 5, PayloadField: bazeldebug.FieldListFrames, ListFrames: &bazeldebug.ListFramesResponse{Frames: []bazeldebug.ProtoFrame{
			{
				FunctionName: "_inner",
				Location:     &bazeldebug.ProtoLocation{Path: "/ws/defs.bzl", LineNumber: 4, ColumnNumber: 5},
				Scopes: []bazeldebug.ProtoScope{
					{Name: "local", Bindings: []bazeldebug.ProtoValue{{Label: "ctx", Description: "<rule ctx>", Type: "ctx", HasChildren: true, ID: 6}}},
				},
			},
		}}},
		{SequenceNumber: 6, PayloadField: bazeldebug.FieldStartDebugging, StartDebugging: &bazeldebug.StartDebuggingResponse{}},
		{SequenceNumber: 7, PayloadField: bazeldebug.FieldPauseThread, PauseThread: &bazeldebug.PauseThreadResponse{}},
		{SequenceNumber: 8, PayloadField: bazeldebug.FieldGetChildren, GetChildren: &bazeldebug.GetChildrenResponse{Children: []bazeldebug.ProtoValue{{Label: "label", Description: "//pkg:t1", Type: "Label"}}}},
		{SequenceNumber: 0, PayloadField: bazeldebug.FieldThreadPaused, ThreadPaused: &bazeldebug.ThreadPausedEvent{Thread: &bazeldebug.ProtoPausedThread{
			ID:                         largeTID,
			Name:                       "worker",
			PauseReason:                bazeldebug.PauseReasonHitBreakpoint,
			Location:                   &bazeldebug.ProtoLocation{Path: "/ws/defs.bzl", LineNumber: 4},
			ConditionalBreakpointError: &bazeldebug.ProtoError{Message: "cond err"},
		}}},
		{SequenceNumber: 0, PayloadField: bazeldebug.FieldThreadContinued, ThreadContinued: &bazeldebug.ThreadContinuedEvent{ThreadID: largeTID}},
	}
	wire := []string{
		"08019a06060a04626f6f6d",
		"0802aa0600",
		"0803b20600",
		"0804ba060f0a0d0a01721201331a03696e742809",
		"0805c206430a410a065f696e6e657212230a056c6f63616c121a0a03637478120a3c72756c65206374783e1a03637478200128061a120a0c2f77732f646566732e627a6c10041805",
		"0806ca0600",
		"0807d20600",
		"0808da061a0a180a056c6162656c12082f2f706b673a74311a054c6162656c",
		"ca3e340a3208aa80808080808080101206776f726b6572180422100a0c2f77732f646566732e627a6c10042a0a0a08636f6e6420657272",
		"d23e0a08aa8080808080808010",
	}
	for i, expected := range evs {
		b, err := hex.DecodeString(wire[i])
		if err != nil {
			t.Fatal(err)
		}
		got, err := bazeldebug.UnmarshalDebugEvent(b)
		if err != nil || !reflect.DeepEqual(got, expected) {
			t.Errorf("event %d: got %+v, %v, want %+v", i, got, err, expected)
		}
	}
}

func TestReadFrameBounds(t *testing.T) {
	// Varint overflow (> 10 bytes).
	overflowBytes := bytes.Repeat([]byte{0x80}, 11)
	if _, err := bazeldebug.ReadDelimitedFrame(bufio.NewReader(bytes.NewReader(overflowBytes))); !errors.Is(err, bazeldebug.ErrVarintOverflow) {
		t.Fatalf("expected ErrVarintOverflow for >10 byte varint, got %v", err)
	}

	// 10th varint byte > 1 overflows uint64.
	overflow10 := append(bytes.Repeat([]byte{0x80}, 9), 0x02)
	if _, err := bazeldebug.ReadDelimitedFrame(bufio.NewReader(bytes.NewReader(overflow10))); !errors.Is(err, bazeldebug.ErrVarintOverflow) {
		t.Fatalf("expected ErrVarintOverflow for 10th byte > 1, got %v", err)
	}

	// Frame > 16 MiB rejected before allocating payload.
	var hugeHdr [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(hugeHdr[:], bazeldebug.MaxFrameBytes+1)
	if _, err := bazeldebug.ReadDelimitedFrame(bufio.NewReader(bytes.NewReader(hugeHdr[:n]))); !errors.Is(err, bazeldebug.ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge, got %v", err)
	}

	// Truncated payload returns io.ErrUnexpectedEOF.
	var trunc bytes.Buffer
	trunc.WriteByte(10) // claims 10 bytes
	trunc.Write([]byte{1, 2, 3})
	if _, err := bazeldebug.ReadDelimitedFrame(bufio.NewReader(&trunc)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF, got %v", err)
	}

}

func TestUnknownFields(t *testing.T) {
	// Field 42, inside an otherwise empty StartDebuggingResponse.
	validEvRaw := []byte{8, 9, 0xca, 6, 3, 0xd0, 2, 1}
	withUnknown := append([]byte(nil), validEvRaw...)
	withUnknown = protowire.AppendTag(withUnknown, 42, protowire.VarintType)
	withUnknown = protowire.AppendVarint(withUnknown, 999)
	withUnknown = protowire.AppendTag(withUnknown, 43, protowire.BytesType)
	withUnknown = protowire.AppendString(withUnknown, "future-field")
	decoded, err := bazeldebug.UnmarshalDebugEvent(withUnknown)
	if err != nil {
		t.Fatalf("expected unknown fields to be skipped cleanly, got %v", err)
	}
	if decoded.StartDebugging == nil || decoded.SequenceNumber != 9 {
		t.Fatalf("unexpected decoded event: %#v", decoded)
	}

	// Unrecognized DebugEvent oneof variant returns structured UnknownEventPayloadError.
	var unknownOneof []byte
	unknownOneof = protowire.AppendTag(unknownOneof, 1, protowire.VarintType)
	unknownOneof = protowire.AppendVarint(unknownOneof, 17)
	unknownOneof = protowire.AppendTag(unknownOneof, 108, protowire.BytesType)
	unknownOneof = protowire.AppendBytes(unknownOneof, []byte{1, 2, 3})
	_, err = bazeldebug.UnmarshalDebugEvent(unknownOneof)
	var uerr *bazeldebug.UnknownEventPayloadError
	if !errors.As(err, &uerr) || !errors.Is(err, bazeldebug.ErrUnknownEventPayload) {
		t.Fatalf("expected UnknownEventPayloadError, got %v", err)
	}
	if uerr.FieldNumber != 108 || uerr.SequenceNumber != 17 {
		t.Fatalf("unexpected UnknownEventPayloadError fields: %+v", uerr)
	}
}

func TestInvalidRequest(t *testing.T) {
	for _, req := range []*bazeldebug.DebugRequest{
		nil, {},
		{Evaluate: &bazeldebug.EvaluateRequest{}, PauseThread: &bazeldebug.PauseThreadRequest{}},
		{Evaluate: &bazeldebug.EvaluateRequest{Statement: string([]byte{0xff})}},
	} {
		if _, err := bazeldebug.MarshalDebugRequest(req); !errors.Is(err, bazeldebug.ErrMalformedMessage) {
			t.Errorf("invalid request %+v: %v", req, err)
		}
	}
}

func TestInvalidEvent(t *testing.T) {
	for name, b := range map[string][]byte{
		"tag":                 {0},
		"truncated":           {0xca, 6, 3, 0},
		"wrong wire type":     {0xc8, 6, 1},
		"invalid text":        {0x9a, 6, 3, 10, 1, 255},
		"nested":              {0xca, 6, 1, 0xff},
		"two replies":         {0xca, 6, 0, 0xd2, 6, 0},
		"two sequences":       {8, 1, 8, 2, 0xca, 6, 0},
		"many empty children": protowire.AppendBytes([]byte{0xda, 6}, bytes.Repeat([]byte{10, 0}, 1<<16)),
	} {
		t.Run(name, func(t *testing.T) {
			if ev, err := bazeldebug.UnmarshalDebugEvent(b); ev != nil || !errors.Is(err, bazeldebug.ErrMalformedMessage) {
				t.Fatalf("got %+v, %v", ev, err)
			}
		})
	}
}

type stalledWriter struct{}

func (stalledWriter) Write([]byte) (int, error) { return 0, nil }

func TestDelimitedStream(t *testing.T) {
	var stream bytes.Buffer
	for _, p := range [][]byte{nil, bytes.Repeat([]byte{1}, 150)} {
		if err := bazeldebug.WriteDelimitedFrame(&stream, p); err != nil {
			t.Fatal(err)
		}
	}
	r := bufio.NewReader(&stream)
	for _, want := range [][]byte{nil, bytes.Repeat([]byte{1}, 150)} {
		got, err := bazeldebug.ReadDelimitedFrame(r)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("frame %x, %v, want %x", got, err, want)
		}
	}
	if _, err := bazeldebug.ReadDelimitedFrame(r); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if err := bazeldebug.WriteDelimitedFrame(stalledWriter{}, nil); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
}
