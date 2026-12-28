package bazeldebug

import (
	"bufio"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-dap"
)

func TestBreakpointIdentityAndPendingHit(t *testing.T) {
	local, remote := net.Pipe()
	defer func() { _ = remote.Close() }()
	if err := remote.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client := NewClient(local, ClientCallbacks{})
	defer func() { _ = client.Close(10 * time.Millisecond) }()
	c := NewBreakpointCoordinator(NewPathResolver(PathResolverConfig{}), client, true)
	reader := bufio.NewReader(remote)
	type result struct {
		b   []dap.Breakpoint
		err error
	}
	publish := func(path string, lines ...int) (int64, <-chan result) {
		done := make(chan result, 1)
		go func() {
			var req []dap.SourceBreakpoint
			for _, line := range lines {
				req = append(req, dap.SourceBreakpoint{Line: line})
			}
			b, err := c.SetFileBreakpoints(t.Context(), path, req)
			done <- result{b, err}
		}()
		raw, err := ReadDelimitedFrame(reader)
		if err != nil {
			t.Fatal(err)
		}
		req, err := UnmarshalDebugRequest(raw)
		if err != nil || req.SetBreakpoints == nil {
			t.Fatalf("request: %+v %v", req, err)
		}
		return req.SequenceNumber, done
	}
	reply := func(seq int64, reject bool) {
		ev := &DebugEvent{SequenceNumber: seq, SetBreakpoints: &SetBreakpointsResponse{}}
		if reject {
			ev.SetBreakpoints = nil
			ev.Error = &ProtoError{Message: "rejected"}
		}
		raw, err := MarshalDebugEvent(ev)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteDelimitedFrame(remote, raw); err != nil {
			t.Fatal(err)
		}
	}
	seq, done := publish("/test.bzl", 10)
	reply(seq, false)
	first := <-done
	if first.err != nil {
		t.Fatal(first.err)
	}
	members := c.AttributeHit(&ProtoLocation{Path: "/test.bzl", LineNumber: 10}).members()
	if len(members) != 1 || members[0].bpID != first.b[0].Id {
		t.Fatalf("hit: %+v", members)
	}
	seq, done = publish("/test.bzl", 10, 20)
	hit := c.AttributeHit(&ProtoLocation{Path: "/test.bzl", LineNumber: 20})
	if pending := hit.members(); len(pending) != 0 {
		t.Fatalf("premature confirmation: %+v", pending)
	}
	reply(seq, false)
	next := <-done
	if next.err != nil {
		t.Fatal(next.err)
	}
	if next.b[0].Id != first.b[0].Id || !next.b[0].Verified {
		t.Fatalf("lost verified identity: first=%+v next=%+v", first.b, next.b)
	}
	if pending := hit.members(); len(pending) != 0 || next.b[1].Verified {
		t.Errorf("acknowledgement credited a new line for a prior stop: hit=%+v response=%+v", pending, next.b)
	}

	// Another spelling resolves to the same server location. The server
	// pauses on the original breakpoint before applying this update.
	for _, reject := range []bool{true, false} {
		seq, done = publish("/./test.bzl", 10)
		early := c.AttributeHit(&ProtoLocation{Path: "/test.bzl", LineNumber: 10})
		reply(seq, reject)
		alias := <-done
		if (alias.err != nil) != reject {
			t.Fatalf("alias reject=%t: %v", reject, alias.err)
		}
		if members := early.members(); len(members) != 1 || members[0].bpID != first.b[0].Id {
			t.Fatalf("early hit credited a pending alias: %+v", members)
		}
		if !reject {
			if alias.b[0].Verified {
				t.Fatalf("alias verified by earlier stop: %+v", alias.b)
			}
			after := c.AttributeHit(&ProtoLocation{Path: "/test.bzl", LineNumber: 10}).members()
			if len(after) != 2 {
				t.Fatalf("post-ack hit should cover both aliases: %+v", after)
			}
		}
	}
	seq, done = publish("/test.bzl")
	retiredHit := c.AttributeHit(&ProtoLocation{Path: "/test.bzl", LineNumber: 20})
	reply(seq, false)
	if cleared := <-done; cleared.err != nil {
		t.Fatal(cleared.err)
	}
	if members := retiredHit.members(); len(members) != 0 {
		t.Fatalf("confirmed removal attributed retired IDs: %+v", members)
	}
}

func TestMissingOutputBaseMappingDiagnostic(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "rules.bzl")
	local, remote := net.Pipe()
	defer func() { _ = remote.Close() }()
	if err := remote.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client := NewClient(local, ClientCallbacks{})
	defer func() { _ = client.Close(10 * time.Millisecond) }()
	c := NewBreakpointCoordinator(NewPathResolver(PathResolverConfig{RepoMappings: map[string]string{"dep": dir}}), client, true)
	done := make(chan []dap.Breakpoint, 1)
	go func() {
		b, err := c.SetFileBreakpoints(t.Context(), file, []dap.SourceBreakpoint{{Line: 1}})
		if err != nil {
			t.Errorf("set breakpoints: %v", err)
		}
		done <- b
	}()
	raw, err := ReadDelimitedFrame(bufio.NewReader(remote))
	if err != nil {
		t.Fatal(err)
	}
	req, err := UnmarshalDebugRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = MarshalDebugEvent(&DebugEvent{SequenceNumber: req.SequenceNumber, SetBreakpoints: &SetBreakpointsResponse{}})
	if err != nil {
		t.Fatal(err)
	}
	if err = WriteDelimitedFrame(remote, raw); err != nil {
		t.Fatal(err)
	}
	b := <-done
	if len(b) != 1 || !strings.Contains(b[0].Message, "outputBase") {
		t.Fatalf("missing mapping diagnostic: %+v", b)
	}
}

func TestBreakpointReplacementUnsupportedAndRollback(t *testing.T) {
	local, remote := net.Pipe()
	defer func() { _ = remote.Close() }()
	if err := remote.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client := NewClient(local, ClientCallbacks{})
	defer func() { _ = client.Close(10 * time.Millisecond) }()
	coordinator := NewBreakpointCoordinator(NewPathResolver(PathResolverConfig{}), client, true)
	reader := bufio.NewReader(remote)
	type result struct {
		breakpoints []dap.Breakpoint
		err         error
	}
	publish := func(path string, requested []dap.SourceBreakpoint, reject bool) ([]dap.Breakpoint, []ProtoBreakpoint, error) {
		t.Helper()
		done := make(chan result, 1)
		go func() {
			bps, err := coordinator.SetFileBreakpoints(t.Context(), path, requested)
			done <- result{bps, err}
		}()
		raw, err := ReadDelimitedFrame(reader)
		if err != nil {
			t.Fatal(err)
		}
		req, err := UnmarshalDebugRequest(raw)
		if err != nil || req.SetBreakpoints == nil {
			t.Fatalf("request: %+v %v", req, err)
		}
		event := &DebugEvent{SequenceNumber: req.SequenceNumber, SetBreakpoints: &SetBreakpointsResponse{}}
		if reject {
			event.SetBreakpoints = nil
			event.Error = &ProtoError{Message: "rejected"}
		}
		raw, err = MarshalDebugEvent(event)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteDelimitedFrame(remote, raw); err != nil {
			t.Fatal(err)
		}
		got := <-done
		return got.breakpoints, req.SetBreakpoints.Breakpoints, got.err
	}
	checkWire := func(got []ProtoBreakpoint, want ...wireLoc) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("wire breakpoints %+v, want %+v", got, want)
		}
		for i, expected := range want {
			if got[i].Location == nil || got[i].Location.Path != expected.path || got[i].Location.LineNumber != expected.line {
				t.Fatalf("wire breakpoints %+v, want %+v", got, want)
			}
		}
	}
	initial, wire, err := publish("/a.bzl", []dap.SourceBreakpoint{{Line: 10}}, false)
	if err != nil || len(initial) != 1 || initial[0].Verified {
		t.Fatalf("initial: %+v %v", initial, err)
	}
	checkWire(wire, wireLoc{"/a.bzl", 10})
	_, wire, err = publish("/b.bzl", []dap.SourceBreakpoint{{Line: 7}}, false)
	if err != nil {
		t.Fatal(err)
	}
	checkWire(wire, wireLoc{"/a.bzl", 10}, wireLoc{"/b.bzl", 7})
	mixed := []dap.SourceBreakpoint{
		{Line: 10}, {Line: 11, Condition: " "}, {Line: 12, HitCondition: "\t"},
		{Line: 13, LogMessage: " "}, {Line: 14, Column: 2}, {Line: 15},
	}
	got, wire, err := publish("/a.bzl", mixed, false)
	if err != nil {
		t.Fatal(err)
	}
	checkWire(wire, wireLoc{"/a.bzl", 10}, wireLoc{"/a.bzl", 15}, wireLoc{"/b.bzl", 7})
	for i, bp := range got {
		if bp.Verified || bp.Message == "" {
			t.Fatalf("item %d must remain unverified with a reason: %+v", i, bp)
		}
	}
	if got[0].Id != initial[0].Id {
		t.Fatalf("identity changed: %+v -> %+v", initial, got)
	}
	if members := coordinator.AttributeHit(&ProtoLocation{Path: "/a.bzl", LineNumber: 15}).members(); len(members) != 1 || members[0].bpID != got[5].Id {
		t.Fatalf("hit %+v", members)
	}
	_, wire, err = publish("/a.bzl", []dap.SourceBreakpoint{{Line: 30}}, true)
	if err == nil {
		t.Fatal("expected rejected replacement")
	}
	checkWire(wire, wireLoc{"/a.bzl", 30}, wireLoc{"/b.bzl", 7})
	again, wire, err := publish("/a.bzl", []dap.SourceBreakpoint{{Line: 10}, {Line: 15}}, false)
	if err != nil {
		t.Fatal(err)
	}
	checkWire(wire, wireLoc{"/a.bzl", 10}, wireLoc{"/a.bzl", 15}, wireLoc{"/b.bzl", 7})
	if again[0].Id != got[0].Id || again[1].Id != got[5].Id || !again[1].Verified {
		t.Fatalf("rollback lost identities or confirmation: %+v -> %+v", got, again)
	}
	clearDone := make(chan error, 1)
	go func() {
		_, err := coordinator.SetFileBreakpoints(t.Context(), "/a.bzl", nil)
		clearDone <- err
	}()
	raw, err := ReadDelimitedFrame(reader)
	if err != nil {
		t.Fatal(err)
	}
	clearReq, err := UnmarshalDebugRequest(raw)
	if err != nil || clearReq.SetBreakpoints == nil {
		t.Fatalf("clear request: %+v %v", clearReq, err)
	}
	checkWire(clearReq.SetBreakpoints.Breakpoints, wireLoc{"/b.bzl", 7})
	pending := coordinator.AttributeHit(&ProtoLocation{Path: "/a.bzl", LineNumber: 15})
	raw, err = MarshalDebugEvent(&DebugEvent{SequenceNumber: clearReq.SequenceNumber, SetBreakpoints: &SetBreakpointsResponse{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteDelimitedFrame(remote, raw); err != nil {
		t.Fatal(err)
	}
	if err := <-clearDone; err != nil {
		t.Fatal(err)
	}
	if members := pending.members(); len(members) != 0 {
		t.Fatalf("confirmed removal attributed retired IDs: %+v", members)
	}
}

func TestBreakpointRepublishTracksAcknowledgedLocations(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "source", "defs.bzl")
	firstBase := filepath.Join(root, "first")
	secondBase := filepath.Join(root, "second")
	resolver := NewPathResolver(PathResolverConfig{OutputBase: firstBase, RepoMappings: map[string]string{"dep": filepath.Dir(file)}})
	local, remote := net.Pipe()
	defer func() { _ = remote.Close() }()
	if err := remote.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client := NewClient(local, ClientCallbacks{})
	defer func() { _ = client.Close(10 * time.Millisecond) }()
	coordinator := NewBreakpointCoordinator(resolver, client, true)
	reader := bufio.NewReader(remote)
	transact := func(run func() error, reject bool) ([]ProtoBreakpoint, error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- run() }()
		raw, err := ReadDelimitedFrame(reader)
		if err != nil {
			t.Fatal(err)
		}
		req, err := UnmarshalDebugRequest(raw)
		if err != nil || req.SetBreakpoints == nil {
			t.Fatalf("request: %+v %v", req, err)
		}
		event := &DebugEvent{SequenceNumber: req.SequenceNumber, SetBreakpoints: &SetBreakpointsResponse{}}
		if reject {
			event.SetBreakpoints = nil
			event.Error = &ProtoError{Message: "rejected"}
		}
		raw, err = MarshalDebugEvent(event)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteDelimitedFrame(remote, raw); err != nil {
			t.Fatal(err)
		}
		return req.SetBreakpoints.Breakpoints, <-done
	}
	var response []dap.Breakpoint
	set := func(path string, line int) func() error {
		return func() error {
			var err error
			response, err = coordinator.SetFileBreakpoints(t.Context(), path, []dap.SourceBreakpoint{{Line: line}})
			return err
		}
	}
	original, err := transact(set(file, 1), false)
	if err != nil {
		t.Fatal(err)
	}
	mappedLocation := func(bps []ProtoBreakpoint, base string) *ProtoLocation {
		t.Helper()
		// Bazel's sandbox can add symlink aliases. Only the explicit
		// external path is evidence for the output base under test.
		want := filepath.Join(base, "external", "dep", "defs.bzl")
		for _, bp := range bps {
			if loc := bp.Location; loc != nil && loc.Path == want && loc.LineNumber == 1 {
				return loc
			}
		}
		t.Fatalf("no breakpoint for %s:1", want)
		return nil
	}
	id := response[0].Id
	coordinator.AttributeHit(mappedLocation(original, firstBase))
	check := func(wantVerified bool) {
		t.Helper()
		if _, err := transact(set(file, 1), false); err != nil {
			t.Fatal(err)
		}
		if len(response) != 1 || response[0].Id != id || response[0].Verified != wantVerified {
			t.Fatalf("want ID %d verified=%t, got %+v", id, wantVerified, response)
		}
	}
	check(true)
	if !resolver.UpdateOutputBase(secondBase) {
		t.Fatal("output base did not change")
	}
	proposed, err := transact(func() error { return coordinator.Republish(t.Context()) }, true)
	if err == nil || len(proposed) == 0 {
		t.Fatalf("expected rejected republish, got %+v %v", proposed, err)
	}
	later, err := transact(set(filepath.Join(root, "unrelated.bzl"), 2), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, previous := range original {
		found := false
		for _, entry := range later {
			found = found || (entry.Location != nil && previous.Location != nil && *entry.Location == *previous.Location)
		}
		if !found {
			t.Fatalf("acknowledged breakpoint missing after rejection: before %+v; later %+v", original, later)
		}
	}
	for _, entry := range later {
		if entry.Location != nil && strings.HasPrefix(entry.Location.Path, secondBase) {
			t.Fatalf("rejected mapping leaked into later request: %+v", later)
		}
	}

	// Rejection preserves the old hit. A successful change of location
	// keeps the logical ID but must wait for a new hit.
	resolver.UpdateOutputBase(firstBase)
	check(true)
	resolver.UpdateOutputBase(secondBase)
	if _, err := transact(func() error { return coordinator.Republish(t.Context()) }, false); err != nil {
		t.Fatal(err)
	}
	check(false)
	coordinator.AttributeHit(mappedLocation(proposed, secondBase))
	check(true)
	resolver.UpdateOutputBase(firstBase)
	check(false)
}
