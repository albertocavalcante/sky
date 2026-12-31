package tester

import (
	"path/filepath"
	"slices"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// execModule runs a source file. Positions, and so tracebacks and the errors in
// reports, have its name for reports, which does not lead back to the path.
//
// With coverage on, a file under test is compiled with a marker at the start of
// each statement, and all of its statements are registered before it runs. So
// code that never runs counts as missing, also in functions that nothing calls
// and in a file that fails.
func (r *Runner) execModule(thread *starlark.Thread, filename string, src []byte, predeclared starlark.StringDict) (starlark.StringDict, error) {
	defer func(outer string) { r.importer = outer }(r.importer)
	r.importer = filename
	name := r.names.Name(filename)
	if r.onSource != nil {
		r.onSource(name, src)
	}
	path := r.coveredPath(filename)
	programs := r.opts.Programs
	if filename == r.testFile {
		programs = nil // runs once, so keeping it would only cost memory
	}
	program := programs.compile(name, src, path != "", predeclared)
	if program.err != nil {
		return nil, program.err
	}
	if path != "" {
		if r.opts.CoverageSource && len(program.positions) > 0 {
			r.coverage.RecordSource(path, src)
		}
		for _, pos := range program.positions {
			r.coverage.RegisterLine(path, int(pos.Line))
		}
		r.addCounts(path, program.positions)
		r.covered[name] = path
	}
	globals, err := program.code.Init(thread, predeclared)
	globals.Freeze()
	return globals, err
}

// addCounts makes room to count the lines of a file. It never replaces the
// counts of a file, because they are not in the report yet. A file without
// statements gets none, so that it stays out of the report.
func (r *Runner) addCounts(path string, positions []syntax.Position) {
	if _, ok := r.counts[path]; ok || len(positions) == 0 {
		return
	}
	last := 0
	for _, pos := range positions {
		last = max(last, int(pos.Line))
	}
	r.counts[path] = make([]int, last+1)
}

// flushCounts adds the statements counted in this run to its coverage. No
// thread of the run may still be executing.
func (r *Runner) flushCounts() {
	for path, counts := range r.counts {
		r.coverage.AddHits(path, counts)
	}
}

// coveredPath returns the path that a file is reported under, or "" if it does
// not count: coverage is off, the file belongs to a mapped repository that the
// caller did not select, or it is a stub file, which stands for the host.
func (r *Runner) coveredPath(filename string) string {
	if r.coverage == nil || slices.Contains(r.stubNames, r.names.Name(filename)) {
		return ""
	}
	path := coveragePath(filename)
	if r.paths != nil && !r.paths.underTest(path, r.opts.CoverageRepos) {
		return ""
	}
	return r.names.Name(path)
}

// setupCoverageHook counts each statement that thread enters. The threads of a
// run take turns on one goroutine, so counting needs no lock.
func (r *Runner) setupCoverageHook(thread *starlark.Thread) {
	if r.coverage == nil {
		return
	}
	var lastFn *starlark.Function
	var path string
	var counts []int
	thread.OnExec = func(fn *starlark.Function, pc uint32) {
		if fn != lastFn {
			lastFn, path = fn, r.covered[fn.Position().Filename()]
			counts = r.counts[path]
		}
		if path == "" {
			return
		}
		if pos, ok := fn.StatementAt(pc); ok {
			if line := int(pos.Line); line < len(counts) {
				counts[line]++
			} else {
				r.coverage.BeforeExec(path, line)
			}
		}
	}
}

// coveragePath normalizes existing source files without changing interpreter
// filenames, relative loads, diagnostics, or in-memory source names.
func coveragePath(filename string) string {
	absolute, err := filepath.Abs(filename)
	if err != nil {
		return filename
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return filename
	}
	return resolved
}
