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
	path := r.coveredPath(filename)
	if path == "" {
		return starlark.ExecFile(thread, name, src, predeclared)
	}
	// The language options are those of ExecFile.
	markers := starlark.CompileOptions{StatementCoverage: true}
	_, program, err := starlark.SourceProgramWithCompileOptions(syntax.LegacyFileOptions(), markers, name, src, predeclared.Has)
	if err != nil {
		return nil, err
	}
	positions := program.StatementPositions()
	if r.opts.CoverageSource && len(positions) > 0 {
		r.coverage.RecordSource(path, src)
	}
	for _, pos := range positions {
		r.coverage.RegisterLine(path, int(pos.Line))
	}
	r.covered[name] = path
	globals, err := program.Init(thread, predeclared)
	globals.Freeze()
	return globals, err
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

// setupCoverageHook counts each statement that thread enters.
func (r *Runner) setupCoverageHook(thread *starlark.Thread) {
	if r.coverage == nil {
		return
	}
	var lastFn *starlark.Function
	var path string
	thread.OnExec = func(fn *starlark.Function, pc uint32) {
		if fn != lastFn {
			lastFn, path = fn, r.covered[fn.Position().Filename()]
		}
		if path == "" {
			return
		}
		if pos, ok := fn.StatementAt(pc); ok {
			r.coverage.BeforeExec(path, int(pos.Line))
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
