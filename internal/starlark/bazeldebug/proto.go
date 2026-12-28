// Package bazeldebug speaks the protocol of Bazel's Starlark debugger.
package bazeldebug

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// MaxFrameBytes bounds the maximum allowed protobuf message length in a single
// length-delimited frame (16 MiB). Frames exceeding this limit are rejected
// before allocating payload memory.
const MaxFrameBytes = 16 << 20

const maxVarintBytes = 10

var (
	// ErrFrameTooLarge is returned when a length-delimited frame exceeds MaxFrameBytes.
	ErrFrameTooLarge = errors.New("bazel debug frame exceeds maximum size")
	// ErrVarintOverflow is returned when a frame length prefix overflows uint64 (> 10 bytes).
	ErrVarintOverflow = errors.New("bazel debug frame length varint overflow")
	// ErrUnknownEventPayload is returned when a DebugEvent carries an unrecognized payload variant.
	ErrUnknownEventPayload = errors.New("unrecognized bazel DebugEvent payload variant")
	// ErrMalformedMessage is returned when protobuf wire decoding fails.
	ErrMalformedMessage = errors.New("malformed bazel debug protobuf message")
)

// UnknownEventPayloadError is a structured error returned when a DebugEvent
// contains an unrecognized oneof payload field number.
type UnknownEventPayloadError struct {
	SequenceNumber int64
	FieldNumber    protowire.Number
}

func (e *UnknownEventPayloadError) Error() string {
	return fmt.Sprintf("%v: field=%d seq=%d", ErrUnknownEventPayload, e.FieldNumber, e.SequenceNumber)
}

func (e *UnknownEventPayloadError) Unwrap() error {
	return ErrUnknownEventPayload
}

// DebugRequest and DebugEvent share the numbers for matching requests
// and replies. See the experimental protocol at
// https://raw.githubusercontent.com/bazelbuild/bazel/fdd85c86597d252bae5d231324971832508ed6db/src/main/java/com/google/devtools/build/lib/starlarkdebug/proto/starlark_debugging.proto
const (
	FieldError             protowire.Number = 99
	FieldSetBreakpoints    protowire.Number = 101
	FieldContinueExecution protowire.Number = 102
	FieldEvaluate          protowire.Number = 103
	FieldListFrames        protowire.Number = 104
	FieldStartDebugging    protowire.Number = 105
	FieldPauseThread       protowire.Number = 106
	FieldGetChildren       protowire.Number = 107
	FieldThreadPaused      protowire.Number = 1001
	FieldThreadContinued   protowire.Number = 1002
)

// Stepping mirrors starlark_debugging.Stepping.
type Stepping int32

const (
	SteppingNone Stepping = 0
	SteppingInto Stepping = 1
	SteppingOver Stepping = 2
	SteppingOut  Stepping = 3
)

func (s Stepping) String() string {
	switch s {
	case SteppingNone:
		return "NONE"
	case SteppingInto:
		return "INTO"
	case SteppingOver:
		return "OVER"
	case SteppingOut:
		return "OUT"
	default:
		return fmt.Sprintf("STEPPING(%d)", int32(s))
	}
}

// PauseReason mirrors starlark_debugging.PauseReason.
type PauseReason int32

const (
	PauseReasonUnset                      PauseReason = 0
	PauseReasonStepping                   PauseReason = 1
	PauseReasonAllThreadsPaused           PauseReason = 2
	PauseReasonPauseThreadRequest         PauseReason = 3
	PauseReasonHitBreakpoint              PauseReason = 4
	PauseReasonConditionalBreakpointError PauseReason = 5
	PauseReasonInitializing               PauseReason = 6
)

func (r PauseReason) String() string {
	switch r {
	case PauseReasonUnset:
		return "UNSET"
	case PauseReasonStepping:
		return "STEPPING"
	case PauseReasonAllThreadsPaused:
		return "ALL_THREADS_PAUSED"
	case PauseReasonPauseThreadRequest:
		return "PAUSE_THREAD_REQUEST"
	case PauseReasonHitBreakpoint:
		return "HIT_BREAKPOINT"
	case PauseReasonConditionalBreakpointError:
		return "CONDITIONAL_BREAKPOINT_ERROR"
	case PauseReasonInitializing:
		return "INITIALIZING"
	default:
		return fmt.Sprintf("PAUSE_REASON(%d)", int32(r))
	}
}

// ProtoError mirrors starlark_debugging.Error.
type ProtoError struct {
	Message string
}

// ProtoLocation mirrors starlark_debugging.Location.
type ProtoLocation struct {
	Path         string
	LineNumber   uint32
	ColumnNumber uint32
}

// ProtoBreakpoint mirrors starlark_debugging.Breakpoint.
type ProtoBreakpoint struct {
	Location   *ProtoLocation
	Expression string
}

// ProtoValue mirrors starlark_debugging.Value.
type ProtoValue struct {
	Label       string
	Description string
	Type        string
	HasChildren bool
	ID          int64
}

// ProtoScope mirrors starlark_debugging.Scope.
type ProtoScope struct {
	Name     string
	Bindings []ProtoValue
}

// ProtoFrame mirrors starlark_debugging.Frame.
type ProtoFrame struct {
	FunctionName string
	Scopes       []ProtoScope
	Location     *ProtoLocation
}

// ProtoPausedThread mirrors starlark_debugging.PausedThread.
type ProtoPausedThread struct {
	ID                         int64
	Name                       string
	PauseReason                PauseReason
	Location                   *ProtoLocation
	ConditionalBreakpointError *ProtoError
}

// DebugRequest mirrors starlark_debugging.DebugRequest.
type DebugRequest struct {
	SequenceNumber    int64
	SetBreakpoints    *SetBreakpointsRequest
	ContinueExecution *ContinueExecutionRequest
	Evaluate          *EvaluateRequest
	ListFrames        *ListFramesRequest
	StartDebugging    *StartDebuggingRequest
	PauseThread       *PauseThreadRequest
	GetChildren       *GetChildrenRequest
}

// SetBreakpointsRequest mirrors starlark_debugging.SetBreakpointsRequest.
type SetBreakpointsRequest struct {
	Breakpoints []ProtoBreakpoint
}

// ContinueExecutionRequest mirrors starlark_debugging.ContinueExecutionRequest.
type ContinueExecutionRequest struct {
	ThreadID int64
	Stepping Stepping
}

// EvaluateRequest mirrors starlark_debugging.EvaluateRequest.
type EvaluateRequest struct {
	ThreadID  int64
	Statement string
}

// ListFramesRequest mirrors starlark_debugging.ListFramesRequest.
type ListFramesRequest struct {
	ThreadID int64
}

// StartDebuggingRequest mirrors starlark_debugging.StartDebuggingRequest.
type StartDebuggingRequest struct{}

// PauseThreadRequest mirrors starlark_debugging.PauseThreadRequest.
type PauseThreadRequest struct {
	ThreadID int64
}

// GetChildrenRequest mirrors starlark_debugging.GetChildrenRequest.
type GetChildrenRequest struct {
	ThreadID int64
	ValueID  int64
}

// DebugEvent mirrors starlark_debugging.DebugEvent.
type DebugEvent struct {
	SequenceNumber    int64
	PayloadField      protowire.Number
	Error             *ProtoError
	SetBreakpoints    *SetBreakpointsResponse
	ContinueExecution *ContinueExecutionResponse
	Evaluate          *EvaluateResponse
	ListFrames        *ListFramesResponse
	StartDebugging    *StartDebuggingResponse
	PauseThread       *PauseThreadResponse
	GetChildren       *GetChildrenResponse
	ThreadPaused      *ThreadPausedEvent
	ThreadContinued   *ThreadContinuedEvent
}

// SetBreakpointsResponse mirrors starlark_debugging.SetBreakpointsResponse.
type SetBreakpointsResponse struct{}

// ContinueExecutionResponse mirrors starlark_debugging.ContinueExecutionResponse.
type ContinueExecutionResponse struct{}

// EvaluateResponse mirrors starlark_debugging.EvaluateResponse.
type EvaluateResponse struct {
	Result *ProtoValue
}

// ListFramesResponse mirrors starlark_debugging.ListFramesResponse.
type ListFramesResponse struct {
	Frames []ProtoFrame
}

// StartDebuggingResponse mirrors starlark_debugging.StartDebuggingResponse.
type StartDebuggingResponse struct{}

// PauseThreadResponse mirrors starlark_debugging.PauseThreadResponse.
type PauseThreadResponse struct{}

// GetChildrenResponse mirrors starlark_debugging.GetChildrenResponse.
type GetChildrenResponse struct {
	Children []ProtoValue
}

// ThreadPausedEvent mirrors starlark_debugging.ThreadPausedEvent.
type ThreadPausedEvent struct {
	Thread *ProtoPausedThread
}

// ThreadContinuedEvent mirrors starlark_debugging.ThreadContinuedEvent.
type ThreadContinuedEvent struct {
	ThreadID int64
}
