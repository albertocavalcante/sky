package debugger_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/dap-go/daptest"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-dap"
)

func TestBreakpointSnappingAndPrintOutput(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "main.star", dedent(`
		# line 1 comment

		x = 10
		y = x + 32
		print('result:', y)
	`))

	c, initResp := startClientWithInit(t)
	if !initResp.Body.SupportsConditionalBreakpoints || !initResp.Body.SupportsLogPoints {
		t.Fatalf("expected conditional breakpoint and logpoint capabilities: %+v", initResp.Body)
	}

	c.Launch(t, map[string]any{"program": prog})

	// Line 1 comment snaps to line 3; line 99 is unverified; malformed hitCondition is unverified.
	bpResp := c.SetBreakpoints(
		t,
		prog,
		dap.SourceBreakpoint{Line: 1},
		dap.SourceBreakpoint{Line: 99},
		dap.SourceBreakpoint{Line: 4, HitCondition: ">= nope"},
		dap.SourceBreakpoint{Line: 4, HitCondition: "% 0"},
	)

	gotVerified := make([]bool, len(bpResp.Body.Breakpoints))
	for i, bp := range bpResp.Body.Breakpoints {
		gotVerified[i] = bp.Verified
	}
	wantVerified := []bool{true, false, false, false}
	if diff := cmp.Diff(wantVerified, gotVerified); diff != "" {
		t.Fatalf("breakpoint verification mismatch (-want +got):\n%s\nbreakpoints: %+v", diff, bpResp.Body.Breakpoints)
	}
	if bpResp.Body.Breakpoints[0].Line != 3 {
		t.Fatalf("bp[0] = %+v, want snapped to line 3", bpResp.Body.Breakpoints[0])
	}

	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "breakpoint" {
		t.Fatalf("stopped reason = %q, want breakpoint", stopped.Body.Reason)
	}

	st := c.StackTrace(t, stopped.Body.ThreadId)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Line != 3 {
		t.Fatalf("unexpected stack frames: %+v", st.Body.StackFrames)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, outputs := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}

	stdout := joinOutputCategory(outputs, "stdout")
	if !strings.Contains(stdout, "result: 42") {
		t.Fatalf("stdout = %q, want to contain 'result: 42'", stdout)
	}

	c.Disconnect(t, false)
}

func TestConditionalHitCountSnappedDuplicatesAndComplexLogpoints(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "loop.star", dedent(`
		total = 0
		for i in range(6):
		    # comment snaps to line 4
		    total += i
		    tag = 'v' + str(i)
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{
		"program":     prog,
		"stopOnEntry": true,
	})

	// Line 3 snaps to line 4 (logpoint with escaped braces, nested dict, and quoted '}')
	// AND line 4 has conditional+hitCount. Both must stay active on snapped line 4!
	c.SetBreakpoints(
		t,
		prog,
		dap.SourceBreakpoint{
			Line:       3,
			LogMessage: `{{iter={ {"i": i}["i"] } end="}"}}`,
		},
		dap.SourceBreakpoint{
			Line:         4,
			Condition:    "i >= 2",
			HitCondition: "== 2",
		},
	)
	c.ConfigurationDone(t)

	// Stop on entry (line 1), step onto line 2, step into loop (line 4) so stepping
	// also exercises logpoint + hitCount evaluation during a step!
	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "entry" {
		t.Fatalf("expected entry stop, got %q", stopped.Body.Reason)
	}

	c.Next(t, stopped.Body.ThreadId)
	stopped, _ = c.DrainUntilStopped(t)
	c.Next(t, stopped.Body.ThreadId)
	stopped, stepOutputs := c.DrainUntilStopped(t)

	logBuf := joinOutputCategory(stepOutputs, "console")
	if !strings.Contains(logBuf, `{iter=0 end="}"}`) {
		t.Fatalf("stepping onto logpoint missed output: %q", logBuf)
	}

	// Continue until conditional+hitCount triggers at i == 3.
	c.Continue(t, stopped.Body.ThreadId)
	stopped, moreOutputs := c.DrainUntilStopped(t)
	logBuf += joinOutputCategory(moreOutputs, "console")

	st := c.StackTrace(t, stopped.Body.ThreadId)
	if evI := c.Evaluate(t, "i", st.Body.StackFrames[0].Id, "repl"); evI.Body.Result != "3" {
		t.Fatalf("conditional+hitCount stopped at i=%s, want 3", evI.Body.Result)
	}

	for _, want := range []string{`{iter=1 end="}"}`, `{iter=2 end="}"}`, `{iter=3 end="}"}`} {
		if !strings.Contains(logBuf, want) {
			t.Fatalf("logpoint output %q missing %q", logBuf, want)
		}
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestEarlyBreakpointsSubstitutePathAndChangedEvent(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "early.star", dedent(`
		# comment line 1
		x = 1
		y = x + 2
	`))
	virtualClientPath := "/virtual/client/early.star"

	c := startClient(t)

	// Set breakpoint BEFORE Launch using an unmapped client path: initially unverified, with a stable ID.
	earlyResp := c.SetBreakpoints(t, virtualClientPath, dap.SourceBreakpoint{Line: 1})
	if len(earlyResp.Body.Breakpoints) != 1 {
		t.Fatalf("got %d breakpoints, want 1", len(earlyResp.Body.Breakpoints))
	}
	earlyBP := earlyResp.Body.Breakpoints[0]
	if earlyBP.Verified || earlyBP.Id == 0 {
		t.Fatalf("earlyBP = %+v, want unverified with non-zero Id", earlyBP)
	}

	// Launch supplies substitutePath mapping /virtual/client -> dir.
	c.Launch(t, map[string]any{
		"program": prog,
		"substitutePath": []map[string]string{
			{"from": "/virtual/client", "to": dir},
		},
	})

	// Launch must emit a BreakpointEvent ("changed") updating earlyBP.Id to verified at snapped line 2.
	changedEv := daptest.ExpectType[*dap.BreakpointEvent](t, c)
	changedOK := changedEv.Body.Reason == "changed" &&
		changedEv.Body.Breakpoint.Id == earlyBP.Id &&
		changedEv.Body.Breakpoint.Verified &&
		changedEv.Body.Breakpoint.Line == 2
	if !changedOK {
		t.Fatalf("unexpected BreakpointEvent: %+v", changedEv.Body)
	}

	c.ConfigurationDone(t)

	stopped, _ := c.DrainUntilStopped(t)
	if stopped.Body.Reason != "breakpoint" {
		t.Fatalf("stopped reason = %q, want breakpoint", stopped.Body.Reason)
	}

	st := c.StackTrace(t, stopped.Body.ThreadId)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Line != 2 {
		t.Fatalf("unexpected stack frame: %+v", st.Body.StackFrames)
	}

	c.Continue(t, stopped.Body.ThreadId)
	exitCode, _ := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0", exitCode)
	}
	c.Disconnect(t, false)
}

func TestFunctionBreakpointsAndLoadedSources(t *testing.T) {
	dir := t.TempDir()
	libPath := writeStarFile(t, dir, "lib.bzl", dedent(`
		def compute(n):
		    res = n * 10
		    return res
	`))
	unusedPath := writeStarFile(t, dir, "unused.star", "x = 1\n")
	mainPath := writeStarFile(t, dir, "main.star", dedent(`
		load(":lib.bzl", "compute")

		def loop_sum(limit):
		    total = 0
		    i = 0
		    while i < limit:
		        total += i
		        i += 1
		    return total

		a = compute(1)
		b = compute(3)
		c = loop_sum(4)
		print(a, b, c)
	`))

	c, initResp := startClientWithInit(t)
	if !initResp.Body.SupportsFunctionBreakpoints || !initResp.Body.SupportsLoadedSourcesRequest {
		t.Fatalf("expected function breakpoint and loadedSources capabilities: %+v", initResp.Body)
	}

	// Set a breakpoint in an unrelated unimported file to verify it is NOT
	// leaked into loadedSources.
	c.SetBreakpoints(t, unusedPath, dap.SourceBreakpoint{Line: 1})

	// Set valid + invalid function breakpoints before Launch and before lib.bzl is loaded.
	fnSeq := c.Send(t, &dap.SetFunctionBreakpointsRequest{
		Request: dap.Request{Command: "setFunctionBreakpoints"},
		Arguments: dap.SetFunctionBreakpointsArguments{
			Breakpoints: []dap.FunctionBreakpoint{
				{
					Name:         "lib.bzl:compute",
					Condition:    "n == 3",
					HitCondition: "== 1",
				},
				{Name: "loop_sum"},
				{Name: ""},
				{
					Name:         "bad_hit",
					HitCondition: "nope",
				},
				{Name: "sub/lib.bzl:compute"},
				{Name: "//pkg:lib.bzl:compute"},
			},
		},
	})
	fnMsg := c.ReadMessage(t)
	fnResp, ok := fnMsg.(*dap.SetFunctionBreakpointsResponse)
	if !ok || fnResp.RequestSeq != fnSeq || !fnResp.Success {
		t.Fatalf("unexpected setFunctionBreakpoints response: %T %#v", fnMsg, fnMsg)
	}

	gotVerified := make([]bool, len(fnResp.Body.Breakpoints))
	for i, bp := range fnResp.Body.Breakpoints {
		gotVerified[i] = bp.Verified
	}
	wantVerified := []bool{true, true, false, false, false, false}
	if diff := cmp.Diff(wantVerified, gotVerified); diff != "" {
		t.Fatalf("function breakpoint verification mismatch (-want +got):\n%s\nbreakpoints: %+v", diff, fnResp.Body.Breakpoints)
	}
	for _, idx := range []int{2, 3, 4, 5} {
		if fnResp.Body.Breakpoints[idx].Message == "" {
			t.Fatalf("expected invalid function breakpoint[%d] to include diagnostic message: %+v", idx, fnResp.Body.Breakpoints[idx])
		}
	}

	c.Launch(t, map[string]any{"program": mainPath})
	c.ConfigurationDone(t)

	// First stop: lib.bzl:compute(3) (compute(1) skipped by condition n == 3).
	stopped1, _ := c.DrainUntilStopped(t)
	if stopped1.Body.Reason != "function breakpoint" {
		t.Fatalf("stop1 reason = %q, want %q", stopped1.Body.Reason, "function breakpoint")
	}

	st1 := c.StackTrace(t, 1)
	if len(st1.Body.StackFrames) == 0 || st1.Body.StackFrames[0].Name != "compute" || st1.Body.StackFrames[0].Line != 2 {
		t.Fatalf("unexpected stop1 stack: %+v", st1.Body.StackFrames)
	}
	if evN := c.Evaluate(t, "n", st1.Body.StackFrames[0].Id, "watch"); evN.Body.Result != "3" {
		t.Fatalf("eval n = %q, want 3", evN.Body.Result)
	}

	// Verify loadedSources returns both main.star and lazily loaded lib.bzl.
	lsSeq := c.Send(t, &dap.LoadedSourcesRequest{
		Request: dap.Request{Command: "loadedSources"},
	})
	lsMsg := c.ReadMessage(t)
	lsResp, ok := lsMsg.(*dap.LoadedSourcesResponse)
	if !ok || lsResp.RequestSeq != lsSeq || !lsResp.Success {
		t.Fatalf("unexpected loadedSources response: %T %#v", lsMsg, lsMsg)
	}

	var loaded []string
	for _, s := range lsResp.Body.Sources {
		loaded = append(loaded, filepath.Base(s.Path))
	}
	if !slices.Contains(loaded, filepath.Base(mainPath)) || !slices.Contains(loaded, filepath.Base(libPath)) {
		t.Fatalf("loadedSources = %v, want both %s and %s", loaded, filepath.Base(mainPath), filepath.Base(libPath))
	}
	if slices.Contains(loaded, filepath.Base(unusedPath)) {
		t.Fatalf("loadedSources = %v must NOT include unimported file %s", loaded, filepath.Base(unusedPath))
	}

	// Second stop: loop_sum(4) triggers ONCE on entry (NOT on each while iteration).
	c.Continue(t, 1)
	stopped2, _ := c.DrainUntilStopped(t)
	if stopped2.Body.Reason != "function breakpoint" {
		t.Fatalf("stop2 reason = %q, want %q", stopped2.Body.Reason, "function breakpoint")
	}

	st2 := c.StackTrace(t, 1)
	if len(st2.Body.StackFrames) == 0 || st2.Body.StackFrames[0].Name != "loop_sum" || st2.Body.StackFrames[0].Line != 4 {
		t.Fatalf("unexpected stop2 stack: %+v", st2.Body.StackFrames)
	}

	// Continue must finish cleanly without re-triggering loop_sum inside the while loop.
	c.Continue(t, 1)
	exitCode, outputs := c.DrainUntilTerminated(t)
	if exitCode != 0 {
		t.Fatalf("exitCode = %d, want 0 (outputs=%+v)", exitCode, outputs)
	}
	c.Disconnect(t, false)
}

func TestAssertionExceptionBreakpointsAndExceptionInfo(t *testing.T) {
	dir := t.TempDir()
	prog := writeStarFile(t, dir, "exc_test.star", dedent(`
		def test_expected_fails():
		    assert.fails(lambda: assert.eq(1, 2))
		    assert.fails(lambda: assert.fails(lambda: None))

		def test_outer_assert_fails_misses():
		    assert.fails(lambda: None)

		def test_real_failure():
		    got = 4
		    want = 5
		    assert.eq(got, want)

		def test_normal_stop():
		    marker = 99
		    assert.eq(marker, 99)
	`))

	c, initResp := startClientWithInit(t)
	if !initResp.Body.SupportsExceptionInfoRequest || len(initResp.Body.ExceptionBreakpointFilters) == 0 {
		t.Fatalf("expected exception breakpoint capabilities: %+v", initResp.Body)
	}

	c.Launch(t, map[string]any{
		"program": prog,
		"mode":    "test",
	})

	// Enable the "assertion" exception breakpoint filter and set an ordinary
	// line breakpoint inside test_normal_stop (line 14).
	c.SetBreakpoints(t, prog, dap.SourceBreakpoint{Line: 14})
	excBPSeq := c.Send(t, &dap.SetExceptionBreakpointsRequest{
		Request: dap.Request{Command: "setExceptionBreakpoints"},
		Arguments: dap.SetExceptionBreakpointsArguments{
			Filters: []string{"assertion"},
		},
	})
	excBPMsg := c.ReadMessage(t)
	excBPResp, ok := excBPMsg.(*dap.SetExceptionBreakpointsResponse)
	if !ok || excBPResp.RequestSeq != excBPSeq || !excBPResp.Success {
		t.Fatalf("unexpected setExceptionBreakpoints response: %T %#v", excBPMsg, excBPMsg)
	}

	c.ConfigurationDone(t)

	// 1. test_expected_fails (including nested assert.fails) must NOT stop;
	// first stop must be test_normal_stop (alphabetical order: test_expected_fails,
	// test_normal_stop, test_outer_assert_fails_misses, test_real_failure).
	var allOutputs []dap.OutputEventBody
	stopNormal, outs0 := c.DrainUntilStopped(t)
	allOutputs = append(allOutputs, outs0...)
	if stopNormal.Body.Reason != "breakpoint" {
		t.Fatalf("stopNormal reason = %q, want %q", stopNormal.Body.Reason, "breakpoint")
	}

	// exceptionInfo on a normal (non-exception) stop must fail cleanly.
	nonExcSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	c.ExpectErrorFor(t, nonExcSeq, "exceptionInfo", false)
	c.Continue(t, 1)

	// 2. test_outer_assert_fails_misses: outermost assert.fails itself fails and MUST stop.
	stopFails, outs1 := c.DrainUntilStopped(t)
	allOutputs = append(allOutputs, outs1...)
	if stopFails.Body.Reason != "exception" {
		t.Fatalf("stopFails reason = %q, want %q", stopFails.Body.Reason, "exception")
	}

	infoFailsSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	infoFailsMsg := c.ReadMessage(t)
	infoFailsResp, ok := infoFailsMsg.(*dap.ExceptionInfoResponse)
	if !ok || infoFailsResp.RequestSeq != infoFailsSeq || infoFailsResp.Body.ExceptionId != "assert.fails" {
		t.Fatalf("unexpected assert.fails exceptionInfo: %T %#v", infoFailsMsg, infoFailsMsg)
	}
	c.Continue(t, 1)

	// 3. test_real_failure stops at assert.eq(got, want).
	stopped, outs2 := c.DrainUntilStopped(t)
	allOutputs = append(allOutputs, outs2...)
	if stopped.Body.Reason != "exception" {
		t.Fatalf("stopped reason = %q, want %q", stopped.Body.Reason, "exception")
	}

	st := c.StackTrace(t, 1)
	if len(st.Body.StackFrames) == 0 || st.Body.StackFrames[0].Name != "test_real_failure" || st.Body.StackFrames[0].Line != 11 {
		t.Fatalf("unexpected exception stack: %+v", st.Body.StackFrames)
	}

	// Inspect live locals before unwinding, and ensure scratch evaluation of a
	// failing assert does NOT nest a second exception pause.
	frameID := st.Body.StackFrames[0].Id
	if got := c.Evaluate(t, "got", frameID, "watch").Body.Result; got != "4" {
		t.Fatalf("eval got = %q, want 4", got)
	}
	if want := c.Evaluate(t, "want", frameID, "watch").Body.Result; want != "5" {
		t.Fatalf("eval want = %q, want 5", want)
	}
	c.EvaluateError(t, "assert.eq(1, 2)", frameID, "repl", true)

	// Invalid threadId in exceptionInfo must error while valid threadId=1 still succeeds.
	badThreadSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 99},
	})
	c.ExpectErrorFor(t, badThreadSeq, "exceptionInfo", false)

	infoSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	infoMsg := c.ReadMessage(t)
	infoResp, ok := infoMsg.(*dap.ExceptionInfoResponse)
	if !ok || infoResp.RequestSeq != infoSeq || !infoResp.Success {
		t.Fatalf("unexpected exceptionInfo response: %T %#v", infoMsg, infoMsg)
	}
	if infoResp.Body.ExceptionId != "assert.eq" || infoResp.Body.Description == "" {
		t.Fatalf("unexpected exceptionInfo body: %+v", infoResp.Body)
	}

	// Resume: failures still propagate normally so both failing tests report FAIL and exit 1.
	c.Continue(t, 1)
	exitCode, outs3 := c.DrainUntilTerminated(t)
	allOutputs = append(allOutputs, outs3...)
	if exitCode != 1 {
		t.Fatalf("exitCode = %d, want 1", exitCode)
	}

	stdout := joinOutputCategory(allOutputs, "stdout")
	stderr := joinOutputCategory(allOutputs, "stderr")
	outputsOK := strings.Contains(stdout, "PASS test_expected_fails") &&
		strings.Contains(stdout, "PASS test_normal_stop") &&
		strings.Contains(stderr, "FAIL test_outer_assert_fails_misses:") &&
		strings.Contains(stderr, "FAIL test_real_failure:")
	if !outputsOK {
		t.Fatalf("unexpected test outputs stdout=%q stderr=%q", stdout, stderr)
	}

	// ExceptionInfo after termination must fail cleanly.
	staleSeq := c.Send(t, &dap.ExceptionInfoRequest{
		Request:   dap.Request{Command: "exceptionInfo"},
		Arguments: dap.ExceptionInfoArguments{ThreadId: 1},
	})
	c.ExpectErrorFor(t, staleSeq, "exceptionInfo", false)
	c.Disconnect(t, false)
}

// Some editors on Windows save files with a byte order mark.
func TestDebugFilesWithAByteOrderMark(t *testing.T) {
	const bom = "\ufeff"

	dir := t.TempDir()
	lib := writeStarFile(t, dir, "lib.star", bom+dedent(`
		def double(n):
		    return n * 2
	`))
	prog := writeStarFile(t, dir, "main.star", bom+dedent(`
		load("lib.star", "double")
		x = double(21)
	`))

	c := startClient(t)
	c.Launch(t, map[string]any{"program": prog})

	for file, line := range map[string]int{lib: 2, prog: 1} {
		bps := c.SetBreakpoints(t, file, dap.SourceBreakpoint{Line: line})
		if got := bps.Body.Breakpoints[0]; !got.Verified || got.Line != line {
			t.Errorf("breakpoint in %s = %+v, want verified at line %d", filepath.Base(file), got, line)
		}
	}

	c.ConfigurationDone(t)

	wantLines := []int{1, 2}
	gotLines := make([]int, 0, len(wantLines))
	for range wantLines {
		stopped, _ := c.DrainUntilStopped(t)
		st := c.StackTrace(t, stopped.Body.ThreadId)
		gotLines = append(gotLines, st.Body.StackFrames[0].Line)
		c.Continue(t, stopped.Body.ThreadId)
	}
	if diff := cmp.Diff(wantLines, gotLines); diff != "" {
		t.Errorf("stopped lines mismatch (-want +got):\n%s", diff)
	}

	if code, output := c.DrainUntilTerminated(t); code != 0 {
		t.Errorf("exit code %d, output %v", code, output)
	}
}
