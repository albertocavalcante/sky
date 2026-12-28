package bazeldebug

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	// DefaultCloseBudget bounds breakpoint removal, worker release and socket close
	// during transport teardown so Bazel's command lock is never held indefinitely.
	DefaultCloseBudget = 500 * time.Millisecond

	// Bazel has no all-workers-quiescent event. Briefly drain delayed worker
	// notifications after the last observed resume, within the close budget.
	detachQuietPeriod = 25 * time.Millisecond

	// WireChannelCapacity bounds the single wire-ordered event channel between
	// readLoop and actorLoop. Overflow fails the session cleanly rather than
	// dropping state transitions or stalling readLoop.
	WireChannelCapacity = 1024
	// Limit queued payload bytes independently of the number of events.
	maxQueuedBytes = 2 * MaxFrameBytes
)

var (
	// ErrClientClosed is returned when an RPC is issued or in flight on a closed client.
	ErrClientClosed = errors.New("bazel debug client closed")
	// ErrWireQueueOverflow is returned when wireCh reaches WireChannelCapacity.
	ErrWireQueueOverflow = errors.New("bazel debug wire event queue overflow")
)

// ClientCallbacks receives wire-ordered asynchronous events and transport
// disconnect notifications synchronously on the single actorLoop goroutine.
type ClientCallbacks struct {
	// OnAsyncEvent handles DebugEvents with SequenceNumber == 0 in exact wire order.
	OnAsyncEvent func(ev *DebugEvent)
	// OnDisconnect is invoked once when the transport terminates (after all
	// earlier wire events have been processed).
	OnDisconnect func(err error)
}

type wireEvent struct {
	event *DebugEvent
	size  int64
}

type callResult struct {
	ev  *DebugEvent
	err error
}

// Requests and their acknowledgements share a protobuf field number.
// A server error is the only other valid reply to any request.
func expectedReply(req *DebugRequest) protowire.Number {
	switch {
	case req.SetBreakpoints != nil:
		return FieldSetBreakpoints
	case req.ContinueExecution != nil:
		return FieldContinueExecution
	case req.Evaluate != nil:
		return FieldEvaluate
	case req.ListFrames != nil:
		return FieldListFrames
	case req.StartDebugging != nil:
		return FieldStartDebugging
	case req.PauseThread != nil:
		return FieldPauseThread
	case req.GetChildren != nil:
		return FieldGetChildren
	default:
		return 0 // MarshalDebugRequest rejects empty requests before writing.
	}
}

type pendingCall struct {
	expected protowire.Number
	onWire   func(*DebugEvent)
	respCh   chan callResult
}

// Client is a wire-ordered single-actor TCP client for Bazel's
// starlark_debugging.proto debug server.
//
// Lock hierarchy: stateMu guards only in-memory control state (closed, closeErr,
// nextSeq, pending) and is NEVER held across network I/O or callbacks.
type Client struct {
	conn   net.Conn
	reader *bufio.Reader

	// writeSem is a 1-buffered semaphore serializing frame writes without holding
	// stateMu, allowing Close(budget) to time out against a wedged writer.
	writeSem chan struct{}

	stateMu  sync.Mutex
	closed   bool
	closeErr error
	nextSeq  int64
	pending  map[int64]*pendingCall

	transportBroken atomic.Bool
	clearSeq        atomic.Int64
	detachSeq       atomic.Int64
	resumeAgain     chan struct{}

	wireCh      chan wireEvent
	queuedBytes atomic.Int64
	closedCh    chan struct{}
	actorDone   chan struct{}
	readDone    chan struct{}
	readErr     error // published to actorLoop by closing wireCh
	closeMu     sync.Mutex
	closeBudget time.Duration
	closeRet    error

	callbacks ClientCallbacks
}

// NewClient wraps an established TCP connection (or net.Pipe in tests) and
// starts the dedicated readLoop -> wireCh -> actorLoop pipeline.
func NewClient(conn net.Conn, callbacks ClientCallbacks) *Client {
	return newClient(conn, callbacks, DefaultCloseBudget)
}

func newClient(conn net.Conn, callbacks ClientCallbacks, closeBudget time.Duration) *Client {
	c := &Client{
		closeBudget: closeBudget,
		conn:        conn,
		reader:      bufio.NewReader(conn),
		writeSem:    make(chan struct{}, 1),
		pending:     make(map[int64]*pendingCall),
		wireCh:      make(chan wireEvent, WireChannelCapacity),
		closedCh:    make(chan struct{}),
		actorDone:   make(chan struct{}),
		readDone:    make(chan struct{}),
		resumeAgain: make(chan struct{}, 1),
		callbacks:   callbacks,
	}
	c.writeSem <- struct{}{}

	go c.readLoop()
	go c.actorLoop()
	return c
}

// Done is closed when the client has begun closing.
func (c *Client) Done() <-chan struct{} {
	return c.closedCh
}

// ActorDone is closed when actorLoop has finished processing all events and exited.
func (c *Client) ActorDone() <-chan struct{} {
	return c.actorDone
}

// Call sends req and awaits its correlated DebugEvent response.
func (c *Client) Call(ctx context.Context, req *DebugRequest) (*DebugEvent, error) {
	return c.CallWithWireHook(ctx, req, nil)
}

// CallWithWireHook sends req and invokes onWire synchronously on the single
// actorLoop goroutine at the exact wire arrival position of the correlated
// response before any subsequent wire event is processed.
func (c *Client) CallWithWireHook(ctx context.Context, req *DebugRequest, onWire func(*DebugEvent)) (*DebugEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, fmt.Errorf("%w: nil DebugRequest", ErrMalformedMessage)
	}

	// Atomically allocate seq >= 1, check !closed, and register pending[seq]
	// BEFORE writing any bytes to the socket.
	c.stateMu.Lock()
	if c.closed {
		err := c.closeErrLocked()
		c.stateMu.Unlock()
		return nil, err
	}
	c.nextSeq++
	seq := c.nextSeq
	pc := &pendingCall{
		expected: expectedReply(req),
		onWire:   onWire,
		respCh:   make(chan callResult, 1),
	}
	c.pending[seq] = pc
	c.stateMu.Unlock()

	wireReq := *req
	wireReq.SequenceNumber = seq
	payload, err := MarshalDebugRequest(&wireReq)
	if err != nil {
		c.deletePending(seq)
		return nil, err
	}

	// Acquire writeSem without holding stateMu.
	select {
	case <-c.writeSem:
	case <-ctx.Done():
		c.deletePending(seq)
		return nil, ctx.Err()
	case <-c.closedCh:
		c.deletePending(seq)
		return nil, c.getCloseErr()
	}

	// Re-check closed after acquiring writeSem before touching the socket.
	if c.isClosed() {
		c.writeSem <- struct{}{}
		c.deletePending(seq)
		return nil, c.getCloseErr()
	}

	if err := ctx.Err(); err != nil {
		c.writeSem <- struct{}{}
		c.deletePending(seq)
		return nil, err
	}
	writeErr := c.writeRequest(ctx, payload)
	// Never let another writer append to an incomplete frame. Close checks
	// the broken flag again once it has acquired the write semaphore.
	if writeErr != nil {
		c.transportBroken.Store(true)
		c.failTransport(fmt.Errorf("bazel debug write failed: %w", writeErr))
	}
	c.writeSem <- struct{}{}
	if writeErr != nil {
		return nil, writeErr
	}

	select {
	case res := <-pc.respCh:
		return res.ev, res.err
	case <-ctx.Done():
		// Only read-only calls can safely abandon a written request. For a
		// mutation, atomically retire the session unless the actor has already
		// claimed this reply. It must finish the hook before the caller returns,
		// otherwise a successful commit could race a local rollback.
		switch pc.expected {
		case FieldListFrames, FieldGetChildren:
			c.deletePending(seq)
			return nil, ctx.Err()
		default:
			err := fmt.Errorf("debug session ended because Bazel request %d has an uncertain outcome: %w", seq, ctx.Err())
			if pc.expected == FieldEvaluate {
				err = fmt.Errorf("debug session ended because the evaluation may still be running in Bazel: %w", ctx.Err())
			}
			if retired, _ := c.retire(seq, err, c.closeBudget); retired {
				return nil, err
			}
			res := <-pc.respCh
			return res.ev, res.err
		}
	}
}

// writeRequest holds the write semaphore until a possible cancellation
// callback has finished. A late callback cannot interrupt the next request.
func (c *Client) writeRequest(ctx context.Context, payload []byte) error {
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		if err := c.conn.SetWriteDeadline(time.Now()); err != nil {
			_ = c.conn.Close()
		}
		close(interrupted)
	})
	err := WriteDelimitedFrame(c.conn, payload)
	if !stop() {
		<-interrupted
		if err != nil {
			return ctx.Err()
		}
		return c.conn.SetWriteDeadline(time.Time{})
	}
	return err
}

// Close releases paused workers and closes the connection. One absolute
// deadline covers acquiring the writer, clearing breakpoints, resuming and draining.
func (c *Client) Close(budget time.Duration) error {
	_, err := c.retire(0, ErrClientClosed, budget)
	return err
}

// retire serializes a user disconnect with cancellation of a written mutation.
// The winner retires pending calls before releasing workers. A concurrent Close
// must not close the socket between the clear and resume commands. Transport
// failures bypass this mutex so a broken writer can always unblock teardown.
func (c *Client) retire(seq int64, cause error, budget time.Duration) (bool, error) {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if !c.closeIfPending(seq, cause) {
		return false, c.closeRet
	}
	if budget <= 0 {
		budget = DefaultCloseBudget
	}
	c.detach(time.Now().Add(budget))
	c.closeRet = c.conn.Close()
	return true, c.closeRet
}

func (c *Client) detach(deadline time.Time) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-timer.C:
		return
	case <-c.writeSem:
		defer func() { c.writeSem <- struct{}{} }()
	}
	if c.transportBroken.Load() || c.conn.SetWriteDeadline(deadline) != nil {
		return
	}
	// Bazel processes commands in order. Pipeline the release so a delayed
	// clear response cannot consume the time left for resuming workers.
	if !c.writeDetach(&DebugRequest{SetBreakpoints: &SetBreakpointsRequest{}}) {
		return
	}
	for time.Now().Before(deadline) {
		if !c.writeDetach(&DebugRequest{ContinueExecution: &ContinueExecutionRequest{}}) {
			return
		}
		select {
		case <-c.readDone:
			return
		case <-timer.C:
			return
		case <-c.resumeAgain:
			// A worker was already entering a breakpoint when we cleared it.
		}
	}
}

// The caller owns writeSem. Never append to a failed or partial write.
func (c *Client) writeDetach(req *DebugRequest) bool {
	c.stateMu.Lock()
	c.nextSeq++
	req.SequenceNumber = c.nextSeq
	c.stateMu.Unlock()
	if req.ContinueExecution != nil {
		c.detachSeq.Store(req.SequenceNumber)
	} else {
		c.clearSeq.Store(req.SequenceNumber)
	}
	raw, err := MarshalDebugRequest(req)
	return err == nil && WriteDelimitedFrame(c.conn, raw) == nil
}

func (c *Client) failTransport(err error) {
	c.markClosed(err)
	_ = c.conn.Close()
}

func (c *Client) markClosed(err error) {
	c.closeIfPending(0, err)
}

// closeIfPending closes unconditionally for seq zero. For other sequences
// it arbitrates cancellation against takePending under the same lock.
func (c *Client) closeIfPending(seq int64, err error) bool {
	if err == nil {
		err = ErrClientClosed
	}
	c.stateMu.Lock()
	if c.closed || (seq != 0 && c.pending[seq] == nil) {
		c.stateMu.Unlock()
		return false
	}
	c.closed = true
	c.closeErr = err
	stale := c.pending
	c.pending = make(map[int64]*pendingCall)
	c.stateMu.Unlock()

	close(c.closedCh)
	for _, pc := range stale {
		pc.respCh <- callResult{err: err}
	}
	return true
}

func (c *Client) isClosed() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.closed
}

func (c *Client) getCloseErr() error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.closeErrLocked()
}

func (c *Client) closeErrLocked() error {
	if c.closeErr != nil {
		return c.closeErr
	}
	return ErrClientClosed
}

func (c *Client) deletePending(seq int64) {
	c.stateMu.Lock()
	delete(c.pending, seq)
	c.stateMu.Unlock()
}

func (c *Client) takePending(seq int64) *pendingCall {
	c.stateMu.Lock()
	pc := c.pending[seq]
	delete(c.pending, seq)
	c.stateMu.Unlock()
	return pc
}

func (c *Client) readLoop() {
	defer close(c.readDone)
	defer close(c.wireCh)

	// Bazel sends the acknowledgement from its command loop, and each
	// continued notification from the worker it just released. Either
	// can arrive first. Closing on the reply alone can break worker writes.
	paused := make(map[int64]struct{})
	var acknowledged int64
	cleared := false

	for {
		raw, err := ReadDelimitedFrame(c.reader)
		if err != nil {
			// The actor owns completion of pending calls. EOF can arrive while
			// a final acknowledgement is still waiting in wireCh.
			c.readErr = err
			return
		}
		ev, err := UnmarshalDebugEvent(raw)
		if err != nil {
			c.readErr = err
			return
		}

		if ev.SequenceNumber == 0 {
			if p := ev.ThreadPaused; p != nil && p.Thread != nil {
				paused[p.Thread.ID] = struct{}{}
				if len(paused) > maxEventMessages {
					c.failTransport(ErrWireQueueOverflow)
					return
				}
			}
			if v := ev.ThreadContinued; v != nil {
				delete(paused, v.ThreadID)
			}
		}
		if seq := c.clearSeq.Load(); seq != 0 && ev.SequenceNumber == seq {
			cleared = true
			continue
		}
		if seq := c.detachSeq.Load(); seq != 0 {
			if ev.SequenceNumber == seq {
				if ev.ContinueExecution == nil {
					return
				}
				acknowledged = seq
			}
			if (cleared || acknowledged == seq) && ev.ThreadPaused != nil {
				// A late pause may race the first resume and need another
				// release. Coalesce concurrent workers without blocking reads.
				select {
				case c.resumeAgain <- struct{}{}:
				default:
				}
			}
			if acknowledged == seq && len(paused) == 0 {
				// The absolute timer in detach still bounds a noisy peer.
				if err := c.conn.SetReadDeadline(time.Now().Add(detachQuietPeriod)); err != nil {
					return
				}
			} else if ev.ThreadPaused != nil {
				// Wait for the next resume acknowledgement and worker events.
				if err := c.conn.SetReadDeadline(time.Time{}); err != nil {
					return
				}
			}
			continue
		}
		size := int64(len(raw))
		if c.queuedBytes.Add(size) > maxQueuedBytes {
			c.failTransport(ErrWireQueueOverflow)
			return
		}
		select {
		case c.wireCh <- wireEvent{event: ev, size: size}:
		case <-c.closedCh:
			c.queuedBytes.Add(-size)
		default:
			c.failTransport(ErrWireQueueOverflow)
			return
		}
	}
}

func (c *Client) actorLoop() {
	defer close(c.actorDone)

	for item := range c.wireCh {
		c.queuedBytes.Add(-item.size)
		ev := item.event
		if c.isClosed() {
			// No events queued behind an uncertain mutation can be attributed safely.
			continue
		}
		if ev.SequenceNumber != 0 {
			pc := c.takePending(ev.SequenceNumber)
			if pc != nil {
				if ev.Error == nil && ev.PayloadField != pc.expected {
					err := fmt.Errorf("%w: sequence %d received payload %d, expected %d", ErrMalformedMessage, ev.SequenceNumber, ev.PayloadField, pc.expected)
					c.failTransport(err)
					pc.respCh <- callResult{err: err}
					continue
				}
				if pc.onWire != nil {
					pc.onWire(ev)
				}
				pc.respCh <- callResult{ev: ev}
			}
			continue
		}
		if c.callbacks.OnAsyncEvent != nil {
			c.callbacks.OnAsyncEvent(ev)
		}
	}

	if c.closeIfPending(0, c.readErr) {
		_ = c.conn.Close()
	}
	if c.callbacks.OnDisconnect != nil {
		c.callbacks.OnDisconnect(c.getCloseErr())
	}
}
