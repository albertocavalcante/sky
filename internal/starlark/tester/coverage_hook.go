package tester

import "go.starlark.net/starlark"

// Register compiler-emitted statement positions before execution so that
// uncalled functions and untaken branches are counted as missing.
func (r *Runner) registerProgramCoverage(program *starlark.Program) {
	for _, pos := range program.StatementPositions() {
		if pos.Line > 0 {
			r.coverage.RegisterLine(pos.Filename(), int(pos.Line))
		}
	}
}

// The execution hook records only exact statement-entry markers, using the
// same compiler metadata that enumerates executable lines.
func (r *Runner) setupCoverageHook(thread *starlark.Thread) {
	if r.coverage == nil {
		return
	}
	thread.OnExec = func(fn *starlark.Function, pc uint32) {
		if pos, ok := fn.StatementAt(pc); ok && pos.Line > 0 {
			r.coverage.BeforeExec(pos.Filename(), int(pos.Line))
		}
	}
}
