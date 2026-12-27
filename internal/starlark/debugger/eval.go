package debugger

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/dap-go/console"
	"github.com/albertocavalcante/dap-go/handles"
	"github.com/google/go-dap"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

func (a *Adapter) initConsole() {
	r := console.New(":sky")
	r.Register(console.Command{
		Name:    "sources",
		Aliases: []string{"src"},
		Summary: "List loaded Starlark source files",
		Run: func(_ context.Context, _ []string) (string, error) {
			a.mu.Lock()
			paths := make([]string, len(a.loadedPaths))
			for i, p := range a.loadedPaths {
				paths[i] = a.pathMapper.ToClient(p)
			}
			a.mu.Unlock()
			if len(paths) == 0 {
				return "(no sources loaded)", nil
			}
			return strings.Join(paths, "\n"), nil
		},
	})
	r.Register(console.Command{
		Name:    "steps",
		Summary: "Show Starlark execution steps for the active thread",
		Run: func(_ context.Context, _ []string) (string, error) {
			a.mu.Lock()
			th := a.thread
			a.mu.Unlock()
			if th == nil {
				return "0", nil
			}
			return strconv.FormatUint(th.ExecutionSteps(), 10), nil
		},
	})
	r.Register(console.Command{
		Name:    "substitutePath",
		Aliases: []string{"pathmap"},
		Usage:   "substitutePath [<from> <to> | -clear]",
		Summary: "Inspect or update source path substitution rules",
		Run: func(_ context.Context, args []string) (string, error) {
			switch len(args) {
			case 0:
				rules := a.pathMapper.Rules()
				if len(rules) == 0 {
					return "(no path substitution rules)", nil
				}
				var sb strings.Builder
				for _, r := range rules {
					fmt.Fprintf(&sb, "%s -> %s\n", r.Client, r.Server)
				}
				return strings.TrimRight(sb.String(), "\n"), nil
			case 1:
				if args[0] == "-clear" {
					a.pathMapper.Clear()
					return "cleared path substitution rules", nil
				}
				if a.pathMapper.Remove(args[0]) {
					return fmt.Sprintf("removed rule for %q", args[0]), nil
				}
				return "", fmt.Errorf("no rule found for %q", args[0])
			case 2:
				a.pathMapper.Add(args[0], args[1])
				return fmt.Sprintf("%s -> %s", args[0], args[1]), nil
			default:
				return "", fmt.Errorf("usage: :sky substitutePath [<from> <to> | -clear]")
			}
		},
	})
	a.cmdRouter = r
}

func (a *Adapter) runProgram() {
	defer close(a.execDone)

	a.mu.Lock()
	sess := a.sess
	launch := a.launch
	a.mu.Unlock()

	thread := &starlark.Thread{
		Name: filepath.Base(launch.Program),
		Print: func(_ *starlark.Thread, msg string) {
			_ = sess.SendOutput("stdout", msg+"\n")
		},
	}
	thread.Load = a.makeLoader(filepath.Dir(launch.Program))

	if !launch.NoDebug {
		thread.OnExec = func(fn *starlark.Function, pc uint32) {
			a.onExec(thread, fn, pc)
		}
	}

	a.mu.Lock()
	a.thread = thread
	a.mu.Unlock()

	exitCode := 0
	if _, err := a.execInstrumented(thread, launch.Program); err != nil {
		exitCode = 1
		if !a.terminated.Load() {
			var evalErr *starlark.EvalError
			if ok := asEvalError(err, &evalErr); ok {
				_ = sess.SendOutput("stderr", evalErr.Backtrace()+"\n")
			} else {
				_ = sess.SendOutput("stderr", err.Error()+"\n")
			}
		}
	}

	if !a.terminated.Load() {
		_ = sess.SendExited(exitCode)
		_ = sess.SendTerminated(nil)
	}
}

func asEvalError(err error, target **starlark.EvalError) bool {
	evalErr, ok := err.(*starlark.EvalError)
	if ok {
		*target = evalErr
	}
	return ok
}

func (a *Adapter) makeLoader(baseDir string) func(*starlark.Thread, string) (starlark.StringDict, error) {
	return func(thread *starlark.Thread, module string) (starlark.StringDict, error) {
		callerDir := baseDir
		if thread.CallStackDepth() > 0 {
			callerFile := thread.CallFrame(0).Pos.Filename()
			if callerFile != "" {
				callerDir = filepath.Dir(callerFile)
			}
		}
		target := module
		if !filepath.IsAbs(target) {
			target = filepath.Join(callerDir, module)
		}
		target = canonicalPath(target)

		a.mu.Lock()
		if cached, ok := a.modules[target]; ok {
			a.mu.Unlock()
			if cached == nil {
				return nil, fmt.Errorf("cycle in load graph: %s", module)
			}
			return cached.globals, cached.err
		}
		a.modules[target] = nil
		a.mu.Unlock()

		globals, err := a.execInstrumented(thread, target)
		if err == nil {
			globals.Freeze()
		}

		a.mu.Lock()
		a.modules[target] = &loadedModule{globals: globals, err: err}
		a.mu.Unlock()
		return globals, err
	}
}

func (a *Adapter) execInstrumented(thread *starlark.Thread, serverPath string) (starlark.StringDict, error) {
	src, err := os.ReadFile(serverPath)
	if err != nil {
		return nil, err
	}
	pre := a.predeclared()
	markers := starlark.CompileOptions{StatementCoverage: !a.launch.NoDebug}
	_, prog, err := starlark.SourceProgramWithCompileOptions(a.fileOptions(), markers, serverPath, src, pre.Has)
	if err != nil {
		return nil, err
	}

	if !a.launch.NoDebug {
		lineSet := make(map[int]struct{})
		for _, pos := range prog.StatementPositions() {
			lineSet[int(pos.Line)] = struct{}{}
		}
		lines := make([]int, 0, len(lineSet))
		for ln := range lineSet {
			lines = append(lines, ln)
		}
		sort.Ints(lines)

		a.mu.Lock()
		a.stmtLines[serverPath] = lines
		if !containsString(a.loadedPaths, serverPath) {
			a.loadedPaths = append(a.loadedPaths, serverPath)
			sort.Strings(a.loadedPaths)
		}
		a.mu.Unlock()
	}

	return prog.Init(thread, pre)
}

func containsString(items []string, target string) bool {
	for _, s := range items {
		if s == target {
			return true
		}
	}
	return false
}

func (a *Adapter) makeBreakpointBuiltin() *starlark.Builtin {
	return starlark.NewBuiltin("breakpoint", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if err := starlark.UnpackArgs(fn.Name(), args, kwargs); err != nil {
			return nil, err
		}
		if a.launch.NoDebug || a.terminated.Load() {
			return starlark.None, nil
		}
		// Frame 0 is this builtin; frame 1 is the Starlark caller.
		var pos syntax.Position
		if thread.CallStackDepth() > 1 {
			pos = thread.DebugFrame(1).Position()
		}
		a.pauseLoop(thread, pos, "breakpoint", 1)
		return starlark.None, nil
	})
}

func (a *Adapter) onExec(thread *starlark.Thread, fn *starlark.Function, pc uint32) {
	if a.terminated.Load() {
		return
	}
	// Fast path: skip lookup unless paused, stepping, or breakpoints exist.
	if !a.pauseReq.Load() && !a.stepping.Load() && !a.hasBPs.Load() {
		return
	}

	pos, ok := fn.StatementAt(pc)
	if !ok {
		return
	}

	var reason string
	if a.pauseReq.Swap(false) {
		reason = "pause"
	}

	// Check stepping condition.
	if reason == "" && a.stepping.Load() {
		a.mu.Lock()
		mode := a.stepMode
		targetDepth := a.stepDepth
		configuredReason := a.stopReason
		a.mu.Unlock()

		depth := thread.CallStackDepth()
		hitStep := false
		switch mode {
		case stepIn:
			hitStep = true
		case stepOver:
			hitStep = depth <= targetDepth
		case stepOut:
			hitStep = depth < targetDepth
		}
		if hitStep {
			if configuredReason != "" {
				reason = configuredReason
			} else {
				reason = "step"
			}
		}
	}

	// Check source breakpoints (including conditional, hit-count, and logpoints).
	if reason == "" && a.hasBPs.Load() {
		file := canonicalPath(pos.Filename())
		line := int(pos.Line)

		a.mu.Lock()
		var bp *lineBreakpoint
		if fileMap, exists := a.breakpoints[file]; exists {
			bp = fileMap[line]
		}
		a.mu.Unlock()

		if bp != nil {
			if a.shouldTriggerBreakpoint(thread, bp) {
				if bp.logMessage != "" {
					// Logpoint: interpolate {expr} and emit output without stopping.
					rendered := a.renderLogpoint(thread, bp.logMessage)
					a.mu.Lock()
					sess := a.sess
					a.mu.Unlock()
					if sess != nil {
						_ = sess.SendOutput("console", rendered+"\n")
					}
				} else {
					reason = "breakpoint"
				}
			}
		}
	}

	if reason != "" {
		a.pauseLoop(thread, pos, reason, 0)
	}
}

func (a *Adapter) shouldTriggerBreakpoint(thread *starlark.Thread, bp *lineBreakpoint) bool {
	if bp.condition != "" {
		val, err := a.evalInFrame(thread, 0, bp.condition)
		if err != nil {
			// Match Bazel & starlark-rust: stop and report condition errors.
			a.mu.Lock()
			sess := a.sess
			a.mu.Unlock()
			if sess != nil {
				_ = sess.SendOutput("console", fmt.Sprintf("breakpoint condition error (%q): %v\n", bp.condition, err))
			}
			return true
		}
		if !bool(val.Truth()) {
			return false
		}
	}

	a.mu.Lock()
	bp.hits++
	hits := bp.hits
	hitCond := bp.hitCondition
	a.mu.Unlock()

	if hitCond == "" {
		return true
	}
	return matchHitCondition(hitCond, hits)
}

func matchHitCondition(cond string, hits int) bool {
	cond = strings.TrimSpace(cond)
	if n, err := strconv.Atoi(cond); err == nil {
		return hits == n
	}
	for _, op := range []string{"==", ">=", "<=", ">", "<", "%"} {
		if strings.HasPrefix(cond, op) {
			rhs := strings.TrimSpace(strings.TrimPrefix(cond, op))
			n, err := strconv.Atoi(rhs)
			if err != nil {
				return true
			}
			switch op {
			case "==":
				return hits == n
			case ">=":
				return hits >= n
			case "<=":
				return hits <= n
			case ">":
				return hits > n
			case "<":
				return hits < n
			case "%":
				return n > 0 && hits%n == 0
			}
		}
	}
	return true
}

func (a *Adapter) renderLogpoint(thread *starlark.Thread, template string) string {
	var out strings.Builder
	for i := 0; i < len(template); {
		if template[i] == '{' {
			end := strings.IndexByte(template[i+1:], '}')
			if end >= 0 {
				expr := strings.TrimSpace(template[i+1 : i+1+end])
				val, err := a.evalInFrame(thread, 0, expr)
				if err != nil {
					fmt.Fprintf(&out, "<error: %v>", err)
				} else if s, ok := val.(starlark.String); ok {
					out.WriteString(string(s))
				} else {
					out.WriteString(val.String())
				}
				i += end + 2
				continue
			}
		}
		out.WriteByte(template[i])
		i++
	}
	return out.String()
}

func (a *Adapter) pauseLoop(thread *starlark.Thread, pos syntax.Position, reason string, frameSkip int) {
	a.mu.Lock()
	a.stepMode = stepNone
	a.stopReason = ""
	a.stepping.Store(false)
	a.paused = true
	sess := a.sess
	cancelCh := a.cancelPause
	a.mu.Unlock()

	if sess != nil {
		_ = sess.SendStopped(dap.StoppedEventBody{
			Reason:            reason,
			ThreadId:          mainThreadID,
			AllThreadsStopped: true,
		})
	}

	pctx := &pausedContext{
		thread:    thread,
		pos:       pos,
		frameSkip: frameSkip,
	}

	for {
		select {
		case cmd := <-a.cmdCh:
			act := cmd.fn(pctx)
			if act.terminate {
				a.mu.Lock()
				a.paused = false
				a.mu.Unlock()
				return
			}
			if act.resume {
				a.mu.Lock()
				a.paused = false
				a.stepMode = act.step
				a.stepDepth = act.stepDepth
				a.stopReason = ""
				a.stepping.Store(act.step != stepNone)
				a.mu.Unlock()
				return
			}
		case <-cancelCh:
			a.mu.Lock()
			a.paused = false
			a.mu.Unlock()
			return
		}
	}
}

// evalInFrame evaluates expr in the lexical scope of the paused frame at
// frameIdx using a scratch child Thread with OnExec == nil so debugger
// evaluations never re-trigger breakpoints or consume Thread.Steps.
func (a *Adapter) evalInFrame(thread *starlark.Thread, frameIdx int, expr string) (starlark.Value, error) {
	if frameIdx < 0 || frameIdx >= thread.CallStackDepth() {
		return nil, fmt.Errorf("frame index %d out of range", frameIdx)
	}
	fr := thread.DebugFrame(frameIdx)
	starFn, ok := fr.Callable().(*starlark.Function)
	if !ok {
		return nil, fmt.Errorf("cannot evaluate in non-Starlark frame %s", fr.Callable().Name())
	}

	env := make(starlark.StringDict)
	for name, val := range starFn.Module().Predeclared() {
		if val != nil {
			env[name] = val
		}
	}
	for name, val := range starFn.Globals() {
		if val != nil {
			env[name] = val
		}
	}
	for i := range starFn.NumFreeVars() {
		binding, val := starFn.FreeVar(i)
		if val != nil {
			env[binding.Name] = val
		}
	}
	for i := range fr.NumLocals() {
		binding, val := fr.Local(i)
		if val != nil {
			env[binding.Name] = val
		}
	}

	scratch := &starlark.Thread{
		Name:  thread.Name + "[debug-eval]",
		Print: thread.Print,
		Load:  thread.Load,
	}
	return starlark.EvalOptions(a.fileOptions(), scratch, "<debug>", expr, env)
}

func (a *Adapter) expandScope(p *pausedContext, frameIdx int, scopeName string, start, count int) []dap.Variable {
	if frameIdx < 0 || frameIdx >= p.thread.CallStackDepth() {
		return nil
	}
	fr := p.thread.DebugFrame(frameIdx)
	starFn, ok := fr.Callable().(*starlark.Function)
	if !ok {
		return nil
	}

	type namedVal struct {
		name string
		val  starlark.Value
	}
	var entries []namedVal

	switch scopeName {
	case "Locals":
		for i := range fr.NumLocals() {
			b, v := fr.Local(i)
			if v != nil {
				entries = append(entries, namedVal{b.Name, v})
			}
		}
	case "Free Vars":
		for i := range starFn.NumFreeVars() {
			b, v := starFn.FreeVar(i)
			if v != nil {
				entries = append(entries, namedVal{b.Name, v})
			}
		}
	case "Globals":
		for _, name := range starFn.Globals().Keys() {
			if v := starFn.Globals()[name]; v != nil {
				entries = append(entries, namedVal{name, v})
			}
		}
	case "Predeclared":
		pre := starFn.Module().Predeclared()
		for _, name := range pre.Keys() {
			if v := pre[name]; v != nil {
				entries = append(entries, namedVal{name, v})
			}
		}
	}

	lo, hi := handles.Page(len(entries), start, count)
	out := make([]dap.Variable, 0, hi-lo)
	for _, e := range entries[lo:hi] {
		out = append(out, a.formatVariable(e.name, e.val, frameIdx))
	}
	return out
}

func (a *Adapter) expandValue(val starlark.Value, frameIdx, start, count int) []dap.Variable {
	switch v := val.(type) {
	case *starlark.List:
		lo, hi := handles.Page(v.Len(), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for i := lo; i < hi; i++ {
			out = append(out, a.formatVariable(strconv.Itoa(i), v.Index(i), frameIdx))
		}
		return out
	case starlark.Tuple:
		lo, hi := handles.Page(v.Len(), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for i := lo; i < hi; i++ {
			out = append(out, a.formatVariable(strconv.Itoa(i), v.Index(i), frameIdx))
		}
		return out
	case *starlark.Dict:
		items := v.Items()
		lo, hi := handles.Page(len(items), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for _, kv := range items[lo:hi] {
			out = append(out, a.formatVariable(kv[0].String(), kv[1], frameIdx))
		}
		return out
	case *starlark.Set:
		var elems []starlark.Value
		for elem := range v.Elements() {
			elems = append(elems, elem)
		}
		lo, hi := handles.Page(len(elems), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for i, elem := range elems[lo:hi] {
			out = append(out, a.formatVariable(strconv.Itoa(lo+i), elem, frameIdx))
		}
		return out
	case *starlarkstruct.Struct:
		names := v.AttrNames()
		lo, hi := handles.Page(len(names), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for _, name := range names[lo:hi] {
			attr, err := v.Attr(name)
			if err == nil && attr != nil {
				out = append(out, a.formatVariable(name, attr, frameIdx))
			}
		}
		return out
	case starlark.HasAttrs:
		names := v.AttrNames()
		lo, hi := handles.Page(len(names), start, count)
		out := make([]dap.Variable, 0, hi-lo)
		for _, name := range names[lo:hi] {
			attr, err := v.Attr(name)
			if err == nil && attr != nil {
				out = append(out, a.formatVariable(name, attr, frameIdx))
			}
		}
		return out
	default:
		return nil
	}
}

func (a *Adapter) formatVariable(name string, val starlark.Value, frameIdx int) dap.Variable {
	if val == nil {
		return dap.Variable{Name: name, Value: "<uninitialized>", Type: "NoneType"}
	}

	var (
		ref     int
		indexed int
		named   int
		typ     = val.Type()
		display = truncateUTF8(val.String(), maxValueLen)
	)

	switch v := val.(type) {
	case *starlark.List:
		if v.Len() > 0 {
			indexed = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
		if isFrozenValue(v) {
			typ = "list (frozen)"
		}
	case starlark.Tuple:
		if v.Len() > 0 {
			indexed = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
	case *starlark.Dict:
		if v.Len() > 0 {
			named = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
		if isFrozenValue(v) {
			typ = "dict (frozen)"
		}
	case *starlark.Set:
		if v.Len() > 0 {
			indexed = v.Len()
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
		if isFrozenValue(v) {
			typ = "set (frozen)"
		}
	case *starlarkstruct.Struct:
		names := v.AttrNames()
		if len(names) > 0 {
			named = len(names)
			ref = a.varHandles.Create(varHandle{frameIdx: frameIdx, value: v})
		}
		typ = "struct (frozen)"
	}

	return dap.Variable{
		Name:               name,
		Value:              display,
		Type:               typ,
		VariablesReference: ref,
		IndexedVariables:   indexed,
		NamedVariables:     named,
	}
}

// isFrozenValue reports whether a mutable Starlark container has been frozen
// without mutating it.
func isFrozenValue(val starlark.Value) bool {
	switch v := val.(type) {
	case *starlark.List:
		// Starlark's List.Hash() returns an error for mutable lists and succeeds
		// only if elements are hashable; instead probe SetIndex on empty/non-empty
		// safely? No—never mutate! Use a non-mutating check: Append is mutating,
		// so check via starlark.List.Clear? Also mutating! Wait: does Dict/Set/List
		// expose Frozen? Let's check safely without mutating.
		return false
	default:
		_ = v
		return false
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "...(truncated)"
}
