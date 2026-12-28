package bazeldebug

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func testPipe(t *testing.T, callbacks ClientCallbacks) (*Client, net.Conn) {
	t.Helper()
	local, remote := net.Pipe()
	if err := remote.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	c := NewClient(local, callbacks)
	t.Cleanup(func() {
		_ = remote.Close()
		_ = c.Close(time.Second)
		select {
		case <-c.ActorDone():
		case <-time.After(2 * time.Second):
			t.Error("client did not terminate")
		}
	})
	return c, remote
}

func sendWire(t *testing.T, w io.Writer, h string) {
	t.Helper()
	payload, err := hex.DecodeString(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteDelimitedFrame(w, payload); err != nil {
		t.Fatal(err)
	}
}

func TestDetachWaitsForAcknowledgementAndWorkers(t *testing.T) {
	const ack = "0802b20600"
	const continued1 = "d23e020801"
	const continued2 = "d23e020802"
	for name, order := range map[string][]string{
		"ack first":       {ack, continued1, continued2},
		"ack interleaved": {continued1, ack, continued2},
		"ack last":        {continued1, continued2, ack},
	} {
		t.Run(name, func(t *testing.T) {
			c, remote := testPipe(t, ClientCallbacks{})
			sendWire(t, remote, "ca3e040a020801")
			sendWire(t, remote, "ca3e040a020802")
			done := make(chan error, 1)
			go func() { done <- c.Close(2 * time.Second) }()
			reader := bufio.NewReader(remote)
			expectDetachRequest(t, reader, 1, 0xaa) // Empty SetBreakpoints.
			// A busy server might not have answered the clear yet.
			expectDetachRequest(t, reader, 2, 0xb2) // Continue all.
			sendWire(t, remote, "0801aa0600")
			for _, payload := range order {
				sendWire(t, remote, payload)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("client ignored a complete detach")
			}
		})
	}
}

func TestDetachWithUnresponsivePeer(t *testing.T) {
	c, remote := testPipe(t, ClientCallbacks{})
	done := make(chan error, 1)
	go func() { done <- c.Close(100 * time.Millisecond) }()
	if _, err := ReadDelimitedFrame(bufio.NewReader(remote)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("unresponsive peer prevented detach")
	}
}

type blockedConn struct {
	net.Conn
	entered chan struct{}
}

func (c *blockedConn) Write(b []byte) (int, error) {
	close(c.entered)
	return c.Conn.Write(b)
}

func TestWriteCancellation(t *testing.T) {
	local, remote := net.Pipe()
	defer func() { _ = remote.Close() }()
	conn := &blockedConn{Conn: local, entered: make(chan struct{})}
	c := NewClient(conn, ClientCallbacks{})
	defer func() { _ = c.Close(time.Second) }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, &DebugRequest{StartDebugging: &StartDebuggingRequest{}})
		result <- err
	}()
	select {
	case <-conn.entered:
	case <-time.After(time.Second):
		t.Fatal("request did not enter Write")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("writer remained blocked on cancelled request")
	}
}

type partialFailConn struct {
	net.Conn
	failWrites bool
}

func (c *partialFailConn) Write(p []byte) (int, error) {
	if c.failWrites {
		return 1, errors.New("simulated partial write failure")
	}
	return c.Conn.Write(p)
}

func TestClientPartialWriteIsTransportFatal(t *testing.T) {
	clientRaw, serverRaw := net.Pipe()
	defer func() { _ = serverRaw.Close() }()

	fc := &partialFailConn{Conn: clientRaw, failWrites: true}
	disconnected := make(chan error, 1)
	cl := NewClient(fc, ClientCallbacks{
		OnDisconnect: func(err error) { disconnected <- err },
	})
	defer func() { _ = cl.Close(100 * time.Millisecond) }()

	_, err := cl.Call(context.Background(), &DebugRequest{
		StartDebugging: &StartDebuggingRequest{},
	})
	if err == nil {
		t.Fatal("expected write error")
	}

	// Transport must now be torn down so subsequent calls never reuse the damaged stream.
	fc.failWrites = false
	_, err = cl.Call(context.Background(), &DebugRequest{
		StartDebugging: &StartDebuggingRequest{},
	})
	if err == nil {
		t.Fatal("expected closed transport error after partial write")
	}

	select {
	case cause := <-disconnected:
		if cause == nil {
			t.Fatal("missing transport error after partial write")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for transport disconnect callback")
	}
}

type wedgedWriteConn struct {
	net.Conn
	writeStarted chan struct{}
	unblockWrite chan struct{}
	closeOnce    sync.Once
}

func (c *wedgedWriteConn) Write(_ []byte) (int, error) {
	select {
	case c.writeStarted <- struct{}{}:
	default:
	}
	<-c.unblockWrite
	return 0, net.ErrClosed
}

func (c *wedgedWriteConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.unblockWrite)
	})
	return c.Conn.Close()
}

func TestClientWedgedWriterBoundedClose(t *testing.T) {
	clientRaw, serverRaw := net.Pipe()
	defer func() { _ = serverRaw.Close() }()

	wc := &wedgedWriteConn{
		Conn:         clientRaw,
		writeStarted: make(chan struct{}, 1),
		unblockWrite: make(chan struct{}),
	}
	cl := NewClient(wc, ClientCallbacks{})

	callDone := make(chan error, 1)
	go func() {
		_, err := cl.Call(context.Background(), &DebugRequest{
			StartDebugging: &StartDebuggingRequest{},
		})
		callDone <- err
	}()

	select {
	case <-wc.writeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("wedged writer did not start")
	}

	budget := 200 * time.Millisecond
	start := time.Now()
	_ = cl.Close(budget)
	elapsed := time.Since(start)

	if elapsed > budget+500*time.Millisecond {
		t.Fatalf("Close(%v) took %v; expected bounded completion", budget, elapsed)
	}
	select {
	case err := <-callDone:
		if err == nil {
			t.Fatal("expected in-flight call to fail on Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight call did not unblock after Close")
	}
}

// Hold the actor while the reader queues a reply, a notification and the
// terminal read error. Dispatch must still honor the order on the wire.
func TestDispatchBeforeDisconnect(t *testing.T) {
	for _, bad := range []bool{false, true} {
		name := "EOF"
		if bad {
			name = "bad payload"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var got []string
			c, remote := testPipe(t, ClientCallbacks{
				OnAsyncEvent: func(ev *DebugEvent) {
					if ev.ThreadContinued.ThreadID == 1 {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
						}
					}
					got = append(got, "continued")
				},
				OnDisconnect: func(error) { got = append(got, "disconnect") },
			})
			result := make(chan error, 1)
			go func() {
				_, err := c.CallWithWireHook(ctx, &DebugRequest{StartDebugging: &StartDebuggingRequest{}}, func(*DebugEvent) { got = append(got, "reply") })
				result <- err
			}()
			if _, err := ReadDelimitedFrame(bufio.NewReader(remote)); err != nil {
				t.Fatal(err)
			}
			sendWire(t, remote, "d23e020801")
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			sendWire(t, remote, "0801ca0600")
			sendWire(t, remote, "d23e020802")
			if bad {
				sendWire(t, remote, "ff")
			}
			_ = remote.Close()
			select {
			case <-c.readDone:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			close(release)
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case <-c.ActorDone():
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if !slices.Equal(got, []string{"continued", "reply", "continued", "disconnect"}) {
				t.Fatalf("callback order %v", got)
			}
		})
	}
}

func TestRejectWrongReply(t *testing.T) {
	c, remote := testPipe(t, ClientCallbacks{})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, &DebugRequest{StartDebugging: &StartDebuggingRequest{}})
		result <- err
	}()
	if _, err := ReadDelimitedFrame(bufio.NewReader(remote)); err != nil {
		t.Fatal(err)
	}
	sendWire(t, remote, "0801b20600") // ContinueExecution, same sequence
	if err := <-result; !errors.Is(err, ErrMalformedMessage) {
		t.Fatalf("wrong reply: %v", err)
	}
}

func TestCancellationAfterWrite(t *testing.T) {
	for _, mutation := range []bool{false, true} {
		name := "frames"
		req := &DebugRequest{ListFrames: &ListFramesRequest{ThreadID: 1}}
		if mutation {
			name = "start"
			req = &DebugRequest{StartDebugging: &StartDebuggingRequest{}}
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// Receiving this event proves the first request reached the server.
			ready := make(chan struct{})
			c, remote := testPipe(t, ClientCallbacks{OnAsyncEvent: func(*DebugEvent) { close(ready) }})
			result := make(chan error, 1)
			go func() { _, err := c.Call(ctx, req); result <- err }()
			reader := bufio.NewReader(remote)
			if _, err := ReadDelimitedFrame(reader); err != nil {
				t.Fatal(err)
			}
			sendWire(t, remote, "d23e020801")
			select {
			case <-ready:
			case <-time.After(time.Second):
				t.Fatal("missing notification")
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancellation stalled")
			}
			if mutation {
				select {
				case <-c.Done():
				default:
					t.Fatal("uncertain mutation left session open")
				}
				return
			}
			sendWire(t, remote, "0801c20600") // Late ListFrames response.
			next, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			go func() { _, err := c.Call(next, &DebugRequest{StartDebugging: &StartDebuggingRequest{}}); result <- err }()
			if _, err := ReadDelimitedFrame(reader); err != nil {
				t.Fatal(err)
			}
			sendWire(t, remote, "0802ca0600")
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func expectDetachRequest(t *testing.T, reader *bufio.Reader, seq, tag byte) {
	t.Helper()
	req, err := ReadDelimitedFrame(reader)
	if err != nil || !bytes.Equal(req, []byte{8, seq, tag, 6, 0}) {
		t.Fatalf("want empty request tag %x seq %d, got %x, %v", tag, seq, req, err)
	}
}

func TestDetachReleasesWorkerRacingClear(t *testing.T) {
	for _, ackFirst := range []bool{false, true} {
		c, remote := testPipe(t, ClientCallbacks{})
		sendWire(t, remote, "ca3e040a020801")
		reader := bufio.NewReader(remote)
		done := make(chan error, 1)
		go func() { done <- c.Close(2 * time.Second) }()
		expectDetachRequest(t, reader, 1, 0xaa)
		sendWire(t, remote, "0801aa0600")
		expectDetachRequest(t, reader, 2, 0xb2)
		if ackFirst {
			sendWire(t, remote, "0802b20600")
		}
		// A worker which selected the old breakpoint publishes its stop late.
		sendWire(t, remote, "ca3e040a020802")
		expectDetachRequest(t, reader, 3, 0xb2)
		if !ackFirst {
			sendWire(t, remote, "0802b20600")
		}
		sendWire(t, remote, "d23e020801")
		sendWire(t, remote, "d23e020802")
		sendWire(t, remote, "0803b20600")
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("detach failed to drain both workers")
		}
	}
}

func TestCancelledEvaluationReleasesWorkers(t *testing.T) {
	for _, lateReply := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "late"}[lateReply], func(t *testing.T) {
			c, remote := testPipe(t, ClientCallbacks{})
			sendWire(t, remote, "ca3e040a020801")
			sendWire(t, remote, "ca3e040a020802")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := c.Call(ctx, &DebugRequest{Evaluate: &EvaluateRequest{ThreadID: 1, Statement: "1+1"}})
				result <- err
			}()
			reader := bufio.NewReader(remote)
			if _, err := ReadDelimitedFrame(reader); err != nil {
				t.Fatal(err)
			}
			cancel()
			<-c.Done()
			closed := make(chan error, 1)
			go func() { closed <- c.Close(time.Second) }()
			if _, err := c.Call(t.Context(), &DebugRequest{ListFrames: &ListFramesRequest{ThreadID: 2}}); !errors.Is(err, context.Canceled) {
				t.Fatalf("unexpected request after evaluation cancellation: %v", err)
			}
			expectDetachRequest(t, reader, 2, 0xaa)
			if lateReply {
				sendWire(t, remote, "0801ba0600")
			}
			expectDetachRequest(t, reader, 3, 0xb2)
			sendWire(t, remote, "0802aa0600")
			sendWire(t, remote, "d23e020801")
			sendWire(t, remote, "0803b20600")
			sendWire(t, remote, "d23e020802")
			if err := <-result; !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "evaluation") || !strings.Contains(err.Error(), "session ended") {
				t.Fatalf("missing explanation of uncertain evaluation: %v", err)
			}
			if err := <-closed; err != nil {
				t.Fatal(err)
			}
			if _, err := ReadDelimitedFrame(reader); !errors.Is(err, io.EOF) {
				t.Fatalf("unexpected retry or incomplete shutdown: %v", err)
			}
		})
	}
}

// No other worker is visibly paused when the first resume completes.
func TestDetachCatchesPauseAfterDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, remote := testPipe(t, ClientCallbacks{})
		reader := bufio.NewReader(remote)
		done := make(chan error, 1)
		go func() { done <- c.Close(time.Second) }()
		expectDetachRequest(t, reader, 1, 0xaa)
		expectDetachRequest(t, reader, 2, 0xb2)
		sendWire(t, remote, "0801aa0600")
		sendWire(t, remote, "0802b20600")
		synctest.Wait()
		time.Sleep(detachQuietPeriod / 2)
		sendWire(t, remote, "ca3e040a020802")
		expectDetachRequest(t, reader, 3, 0xb2)
		// The first read deadline must no longer be active after the late pause.
		time.Sleep(2 * detachQuietPeriod)
		sendWire(t, remote, "0803b20600")
		sendWire(t, remote, "d23e020802")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
