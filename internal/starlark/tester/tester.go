// Package tester provides a test runner for Starlark files.
//
// It discovers test functions, executes them using starlark-go,
// and reports results. Supports setup/teardown functions and
// provides a built-in assertion module.
package tester

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/albertocavalcante/sky/internal/reportpath"
	"github.com/albertocavalcante/sky/internal/starlark/coverage"
	"github.com/albertocavalcante/sky/internal/starlark/source"

	"go.starlark.net/lib/json"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// TestResult represents the result of running a single test.
type TestResult struct {
	// Name is the test function name.
	Name string

	// File is the source file containing the test.
	File string

	// Passed indicates whether the test passed.
	Passed bool

	// Skipped indicates the test was skipped (not run).
	Skipped bool

	// SkipReason is the reason for skipping (if any).
	SkipReason string

	// XFail indicates the test was expected to fail.
	XFail bool

	// XFailReason is the reason for expecting failure (if any).
	XFailReason string

	// XPass indicates an xfail test unexpectedly passed (counted as failure).
	XPass bool

	// Duration is how long the test took.
	Duration time.Duration

	// Error contains the error if the test failed.
	Error error

	// Output contains any output captured during the test.
	Output string

	// bodyFailed is set when the only error came from the test body, not from
	// setup, fixtures or teardown.
	bodyFailed bool
}

// applyXFail applies the xfail mark. It expects the test body to fail: an error
// in setup, fixtures or teardown stays an ordinary failure.
func (t *TestResult) applyXFail(meta TestMeta) {
	if !meta.XFail || (!t.Passed && !t.bodyFailed) {
		return
	}
	t.XFail = true
	t.XFailReason = meta.XFailReason
	if t.Passed {
		// Test passed but was expected to fail - this is XPASS (failure)
		t.XPass = true
		t.Passed = false
	} else {
		// Test failed as expected - this is success
		t.Passed = true
		t.Error = nil
	}
}

// FileResult represents the results of running all tests in a file.
type FileResult struct {
	// File is the name of the test file for reports. It can be another spelling
	// of the path, so do not compare it with one.
	File string

	// Path is the path that the caller gave.
	Path string

	// Output contains output captured while loading the test file.
	Output string

	// Tests contains results for each test function.
	Tests []TestResult

	// SetupError contains any error from setup().
	SetupError error

	// TeardownError contains any error from teardown().
	TeardownError error

	// Duration is total time for all tests in this file.
	Duration time.Duration
}

// Summary returns counts of passed, failed, and skipped tests.
func (fr *FileResult) Summary() (passed, failed int) {
	for _, t := range fr.Tests {
		if t.Skipped {
			// Skipped tests don't count as pass or fail
			continue
		}
		if t.XPass {
			// Unexpected pass is a failure
			failed++
		} else if t.XFail && !t.Passed {
			// Expected failure that failed - counts as pass
			passed++
		} else if t.Passed {
			passed++
		} else {
			failed++
		}
	}
	return
}

// SkippedCount returns the number of skipped tests.
func (fr *FileResult) SkippedCount() int {
	count := 0
	for _, t := range fr.Tests {
		if t.Skipped {
			count++
		}
	}
	return count
}

// HasFailures returns true if any test in this file failed.
func (fr *FileResult) HasFailures() bool {
	_, failed := fr.Summary()
	return failed > 0
}

// RunResult contains all results from a test run.
type RunResult struct {
	// Files contains results for each file.
	Files []FileResult

	// SelectionErrors lists requested selections that matched no test.
	SelectionErrors []string

	// CoverageFile is the absolute path of the coverage report that this run
	// wrote, if any.
	CoverageFile string

	// Duration is total time for the entire run.
	Duration time.Duration
}

// Summary returns total counts of passed and failed tests.
func (rr *RunResult) Summary() (passed, failed, files int) {
	files = len(rr.Files)
	for _, fr := range rr.Files {
		p, f := fr.Summary()
		passed += p
		failed += f
	}
	return
}

// HasFailures returns true if any test failed.
func (rr *RunResult) HasFailures() bool {
	_, failed, _ := rr.Summary()
	return failed > 0
}

// Options configures the test runner.
type Options struct {
	// TestPrefix is the prefix for test functions (default: "test_").
	TestPrefix string

	// Predeclared contains additional predeclared values.
	// The assert module is always available unless DisableAssert is true.
	Predeclared starlark.StringDict

	// DisableAssert disables the built-in assert module.
	DisableAssert bool

	// Verbose enables verbose output.
	Verbose bool

	// Coverage counts the statements that run, by line.
	Coverage bool

	// CoverageSource includes compiled source text in coverage profiles.
	CoverageSource bool

	// CoverageCollector is the collector to use for coverage.
	// If nil and Coverage is true, a default collector is created.
	CoverageCollector *coverage.DefaultCollector

	// Filter is a test name filter pattern.
	// Supports "not <pattern>" to exclude tests matching pattern.
	Filter string

	// MarkerFilter filters tests by marker.
	// Supports "not <marker>" to exclude tests with marker.
	MarkerFilter string

	// TestNames filters to specific test function names.
	// If set, only these tests will run (used by :: syntax).
	TestNames []string

	// Preludes is a list of prelude file paths to load before each test file.
	// Prelude globals become available in the test scope.
	Preludes []string

	// Stubs are Starlark files that stand for the host. Their names are visible
	// in every file of a run, including loaded ones. See stubs.go.
	Stubs []string

	// Loads says where load labels point. The zero value has no repositories:
	// only relative paths and ":file" labels work.
	Loads LoadOptions

	// CoverageRepos names the mapped repositories whose files count in coverage.
	// The others are dependencies. The repository of the test always counts.
	CoverageRepos []string

	// Timeout is the maximum duration for each test.
	// If zero, no timeout is applied.
	Timeout time.Duration

	// FailFast stops running tests after the first failure.
	FailFast bool

	// UpdateSnapshots when true, updates snapshots instead of comparing.
	// Use with -u or --update-snapshots flag.
	UpdateSnapshots bool

	// SnapshotOwners is shared by all runners of one run so that snapshot name
	// collisions are detected across test files. Optional: a runner without it
	// detects collisions only among its own tests.
	SnapshotOwners *SnapshotOwners

	// Names is shared by all runners of one run, so that they look up directories
	// once. Optional.
	Names *reportpath.Names

	// Programs is shared by all runners of one run, so that they compile a
	// library once. Optional.
	Programs *Programs
}

// DefaultOptions returns sensible defaults.
func DefaultOptions() Options {
	return Options{
		TestPrefix:  "test_",
		Predeclared: make(starlark.StringDict),
	}
}

// Runner executes Starlark tests.
type Runner struct {
	ctx       context.Context
	output    captureBuffer
	opts      Options
	collected *coverage.DefaultCollector // of all runs, maybe shared with other runners
	coverage  *coverage.DefaultCollector // of the current run
	snapshot  *SnapshotManager
	mock      *MockManager
	paths     *loadPaths // of the current run
	stubs     StubLog
	load      func(*starlark.Thread, string) (starlark.StringDict, error)

	names     *reportpath.Names
	stubNames []string                      // names of the stub files
	onSource  func(name string, src []byte) // if set, gets each file before it runs
	testFile  string                        // path of the current run
	importer  string                        // path of the file whose top level runs; only that can load
	covered   map[string]string             // name in the coverage report by name in positions, of files that count
	counts    map[string][]int              // runs of each line, by name in the coverage report
}

// New creates a new test runner.
func New(opts Options) *Runner {
	if opts.TestPrefix == "" {
		opts.TestPrefix = "test_"
	}
	if opts.Predeclared == nil {
		opts.Predeclared = make(starlark.StringDict)
	}

	r := &Runner{opts: opts}

	// Set up coverage collector if enabled
	if opts.Coverage {
		if opts.CoverageCollector != nil {
			r.collected = opts.CoverageCollector
		} else {
			r.collected = coverage.NewCollector()
		}
	}

	// Create snapshot manager (always available, but compare behavior depends on UpdateSnapshots)
	r.snapshot = NewSnapshotManager(opts.UpdateSnapshots)
	r.snapshot.owners = opts.SnapshotOwners

	// Create mock manager (always available)
	r.mock = NewMockManager()

	return r
}

// CoverageReport returns the coverage report if coverage is enabled.
// Returns nil if coverage is disabled.
func (r *Runner) CoverageReport() *coverage.Report {
	if r.collected == nil {
		return nil
	}
	return r.collected.Report()
}

// captureLimit bounds each module or test output stream. The truncation marker
// is additional to the limit and output is always valid UTF-8.
const captureLimit = 1 << 20
const captureTruncated = "\n[output truncated]\n"

type captureBuffer struct {
	text      strings.Builder
	truncated bool
}

func (b *captureBuffer) writeText(s string) {
	if b.truncated {
		return
	}
	for _, r := range s {
		if b.text.Len()+utf8.RuneLen(r) > captureLimit {
			b.text.WriteString(captureTruncated)
			b.truncated = true
			return
		}
		b.text.WriteRune(r)
	}
}
func (b *captureBuffer) print(_ *starlark.Thread, msg string) {
	b.writeText(msg)
	b.writeText("\n")
}
func (b *captureBuffer) String() string { return b.text.String() }
func (b *captureBuffer) Reset() {
	b.text.Reset()
	b.truncated = false
}

func (r *Runner) capturePrint(thread *starlark.Thread, msg string) { r.output.print(thread, msg) }

// execFile bounds module initialization independently for each loaded file.
func (r *Runner) execFile(thread *starlark.Thread, filename string, src []byte, predeclared starlark.StringDict) (starlark.StringDict, error) {
	defer r.cancelThreadOnContext(thread)()
	if r.opts.Timeout > 0 {
		timer := time.AfterFunc(r.opts.Timeout, func() { thread.Cancel(fmt.Sprintf("test timeout after %s", r.opts.Timeout)) })
		defer timer.Stop()
	}
	globals, err := r.execModule(thread, filename, source.WithoutBOM(src), predeclared)
	return globals, r.stubs.Take(err)
}

func (r *Runner) setStubNames() {
	r.stubNames = nil
	for _, path := range r.opts.Stubs {
		r.stubNames = append(r.stubNames, r.names.Name(path))
	}
}

// LoadStubs adds frozen host definitions to a caller-owned environment. Discard
// the environment on error. Check the returned log after each module and test.
// As with Runner, all access belongs to one execution goroutine. onSource gets the
// source of each file and its name in positions, before the file runs.
func LoadStubs(ctx context.Context, paths []string, predeclared starlark.StringDict, onSource func(name string, src []byte)) (*StubLog, error) {
	r := New(Options{Stubs: paths})
	r.ctx = ctx
	r.onSource = onSource
	r.names = reportpath.New()
	r.setStubNames()
	if err := r.loadStubs(predeclared); err != nil {
		return nil, err
	}
	return &r.stubs, nil
}

// RunFile runs all tests in a single file.
func (r *Runner) RunFile(filename string, src []byte) (*FileResult, error) {
	return r.RunFileContext(context.Background(), filename, src)
}

// RunFileContext runs one file and cancels active Starlark execution when ctx
// ends. Like Runner itself, it must not be called concurrently. Teardown retains
// its independent timeout so cancellation does not skip cleanup. Blocking host
// functions and filesystem operations cannot be interrupted by this context.
func (r *Runner) RunFileContext(ctx context.Context, filename string, src []byte) (result *FileResult, runErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.ctx = ctx
	defer func() {
		if err := ctx.Err(); err != nil {
			result, runErr = nil, err
		}
		r.ctx = nil
	}()
	start := time.Now()
	r.output.Reset()
	r.stubs = StubLog{}
	r.covered = make(map[string]string)
	r.counts = make(map[string][]int)
	if r.collected != nil {
		r.coverage = coverage.NewCollector()
		defer func() {
			r.flushCounts()
			r.collected.Merge(r.coverage)
		}()
	}
	if r.names = r.opts.Names; r.names == nil {
		r.names = reportpath.New()
	}
	r.setStubNames()
	shown := r.names.Name(filename)
	result = &FileResult{File: shown, Path: filename}

	// Build predeclared with assert module
	basePredeclared := r.buildPredeclared()
	r.paths = newLoadPaths(r.opts.Loads, filename)
	r.testFile = filename
	r.load = newModuleLoader(r.paths, func(*starlark.Thread) string { return r.importer }, func(thread *starlark.Thread, path string, src []byte) (starlark.StringDict, error) {
		globals, err := r.execModule(thread, path, src, basePredeclared)
		return globals, r.stubs.Take(err)
	})
	if err := r.loadStubs(basePredeclared); err != nil {
		return nil, err
	}

	// Load preludes (if any) to get additional predeclared values
	predeclared, err := r.loadPreludes(basePredeclared)
	if err != nil {
		return nil, err
	}

	// Load conftest.star files for fixtures
	conftestFixtures, err := r.loadConftestFixtures(filename, predeclared)
	if err != nil {
		return nil, err
	}

	// Parse and execute the file
	thread := &starlark.Thread{Name: filename, Print: r.capturePrint, Load: r.load}

	r.setupCoverageHook(thread)

	globals, err := r.execFile(thread, filename, src, predeclared)
	if err != nil {
		return nil, fmt.Errorf("executing %s: %w", shown, err)
	}
	result.Output = r.output.String()

	// Find test functions
	testFuncs := r.findTestFunctions(globals)

	fixtureRegistry := conftestFixtures
	fixtureRegistry.StartFile(globals, r.mock)

	// Extract __test_params__ for parametrized tests
	testParams, err := extractTestParams(globals)
	if err != nil {
		return nil, err
	}

	// Extract __test_meta__ for markers, skip, xfail
	testMeta, err := ExtractTestMeta(globals)
	if err != nil {
		return nil, err
	}

	// Look for setup and teardown
	setupFn, _ := globals["setup"].(*starlark.Function)
	teardownFn, _ := globals["teardown"].(*starlark.Function)

	// Run tests (applying filter)
	for _, name := range testFuncs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fn := globals[name].(*starlark.Function)

		// Get metadata for this test
		meta := testMeta[name]

		// Check marker filter
		if !r.matchesMarkerFilter(meta) {
			continue // Skip tests that don't match marker filter
		}

		// Check if this test has parameters
		if params, ok := testParams[name]; ok {
			// Run parametrized test for each case
			for _, pc := range params {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				virtualName := pc.virtualName(name)
				if !r.matchesFilter(virtualName) {
					continue // Skip tests that don't match filter
				}

				// Check for skip
				if meta.Skip {
					testResult := TestResult{
						Name:       virtualName,
						File:       shown,
						Skipped:    true,
						SkipReason: meta.SkipReason,
						Passed:     true, // Skipped counts as passed for exit code
					}
					result.Tests = append(result.Tests, testResult)
					continue
				}

				testResult := r.runParametrizedTest(thread, virtualName, shown, fn, setupFn, teardownFn, predeclared, fixtureRegistry, pc.caseDict)
				testResult.File = shown

				r.applyStubMisuse(&testResult, fixtureRegistry)
				testResult.applyXFail(meta)

				result.Tests = append(result.Tests, testResult)

				// Clear test-scoped fixture cache and mock state between tests
				fixtureRegistry.FinishTest(false)

				// Fail-fast: stop after first failure
				if r.opts.FailFast && !testResult.Passed {
					break
				}
			}
			// Check fail-fast at file level too
			if r.opts.FailFast && result.HasFailures() {
				break
			}
		} else {
			// Regular non-parametrized test
			if !r.matchesFilter(name) {
				continue // Skip tests that don't match filter
			}

			// Check for skip
			if meta.Skip {
				testResult := TestResult{
					Name:       name,
					File:       shown,
					Skipped:    true,
					SkipReason: meta.SkipReason,
					Passed:     true, // Skipped counts as passed for exit code
				}
				result.Tests = append(result.Tests, testResult)
				continue
			}

			testResult := r.runSingleTest(thread, name, shown, fn, setupFn, teardownFn, predeclared, fixtureRegistry)
			testResult.File = shown

			r.applyStubMisuse(&testResult, fixtureRegistry)
			testResult.applyXFail(meta)

			result.Tests = append(result.Tests, testResult)

			// Clear test-scoped fixture cache between tests
			fixtureRegistry.FinishTest(false)

			// Fail-fast: stop after first failure
			if r.opts.FailFast && !testResult.Passed {
				break
			}
		}
	}

	result.Duration = time.Since(start)
	return result, nil
}

// loadConftestFixtures searches for conftest.star files up the directory tree
// and loads fixtures from them.
func (r *Runner) loadConftestFixtures(filename string, predeclared starlark.StringDict) (*FixtureRegistry, error) {
	registry := NewFixtureRegistry()

	// Find conftest.star files from the test file's directory up to root
	conftestPaths := r.findConftestFiles(filename)

	// Load conftest files in order from root to leaf (so closer ones override)
	for i := len(conftestPaths) - 1; i >= 0; i-- {
		conftestPath := conftestPaths[i]
		src, err := os.ReadFile(conftestPath)
		if err != nil {
			return nil, fmt.Errorf("reading conftest %s: %w", conftestPath, err)
		}

		thread := &starlark.Thread{Name: conftestPath, Print: r.capturePrint, Load: r.load}
		r.setupCoverageHook(thread)
		globals, err := r.execFile(thread, conftestPath, src, predeclared)
		if err != nil {
			return nil, fmt.Errorf("executing conftest %s: %w", r.names.Name(conftestPath), err)
		}

		registry.addGlobals(globals)
	}

	return registry, nil
}

// findConftestFiles finds conftest.star files from the test file's directory up to root.
func (r *Runner) findConftestFiles(filename string) []string {
	cwd, _ := os.Getwd()
	var paths []string
	for _, path := range conftestCandidates(filename, cwd) {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			paths = append(paths, path)
		}
	}
	return paths
}

// HasConftest reports whether fixture discovery would find a conftest, without
// executing it. Cwd sets the fallback boundary; empty uses the process cwd.
// An inaccessible candidate is an error rather than proof of absence.
func HasConftest(filename, cwd string) (bool, error) {
	// Keep the caller's path spelling on both sides of the boundary check.
	// Resolving symlinks could hide a conftest beside a linked test file.
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return false, err
	}
	filename, err = filepath.Abs(filename)
	if err != nil {
		return false, err
	}
	for _, path := range conftestCandidates(filename, cwd) {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if info.Mode().IsRegular() {
			return true, nil
		}
	}
	return false, nil
}

// LoadDebugFixtures reads conftests in discovery order using the selected
// launch paths. The adapter executes their source on its cancellable thread.
func LoadDebugFixtures(ctx context.Context, filename, cwd string, execute func(string, []byte) (starlark.StringDict, error)) (*FixtureRegistry, error) {
	filename, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	cwd, err = filepath.Abs(cwd)
	if err != nil {
		return nil, err
	}
	registry := NewFixtureRegistry()
	boundary := conftestBoundary(filepath.Dir(filename), cwd)
	if boundary == "" {
		return nil, fmt.Errorf("no project marker above %s and test is outside cwd %s; set cwd to the test project", filename, cwd)
	}
	root, err := filepath.EvalSymlinks(boundary)
	if err != nil {
		return nil, err
	}
	paths := conftestPaths(filepath.Dir(filename), boundary)
	for i := len(paths) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := paths[i]
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		src, _, err := readModule(real, root)
		if err != nil {
			return nil, fmt.Errorf("reading conftest %s: %w", path, err)
		}
		globals, err := execute(path, src)
		if err != nil {
			return nil, fmt.Errorf("executing conftest %s: %w", path, err)
		}
		registry.addGlobals(globals)
	}
	return registry, nil
}

// conftestCandidates returns existing and missing paths within the same
// boundary used by execution, so watchers notice creation as well as edits.
func conftestCandidates(filename, cwd string) []string {
	dir := filepath.Dir(filename)
	if !filepath.IsAbs(dir) {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	return conftestPaths(dir, conftestBoundary(dir, cwd))
}

func conftestBoundary(dir, cwd string) string {
	// Find the nearest project marker before falling back to cwd.
	for current := dir; filepath.Dir(current) != current; current = filepath.Dir(current) {
		for _, marker := range []string{"config.sky", "sky.star", "sky.toml", ".git", "MODULE.bazel", "WORKSPACE", "WORKSPACE.bazel"} {
			if _, err := os.Stat(filepath.Join(current, marker)); err == nil {
				return current
			}
		}
	}
	if cwd != "" && isWithin(cwd, dir) {
		return cwd
	}
	return ""
}

func conftestPaths(dir, boundary string) []string {
	var conftestPaths []string
	// Marker-free external paths retain ancestor lookup, excluding filesystem root.
	for filepath.Dir(dir) != dir {
		conftestPaths = append(conftestPaths, filepath.Join(dir, "conftest.star"))

		if rel, err := filepath.Rel(boundary, dir); err == nil && rel == "." {
			break
		}
		dir = filepath.Dir(dir)
	}

	return conftestPaths
}

// buildPredeclared constructs the predeclared values including assert.
func (r *Runner) buildPredeclared() starlark.StringDict {
	predeclared := make(starlark.StringDict)

	// Copy user predeclared
	for k, v := range r.opts.Predeclared {
		predeclared[k] = v
	}

	// Add assert module unless disabled
	if !r.opts.DisableAssert {
		predeclared["assert"] = NewAssertModule()
	}

	// Add struct builtin (ubiquitous in Bazel/Starlark codebases)
	predeclared["struct"] = starlark.NewBuiltin("struct", starlarkstruct.Make)

	// Add json module for JSON parsing/serialization in tests
	predeclared["json"] = json.Module

	return predeclared
}

// loadPreludes loads prelude files and returns their combined globals.
// Returns an error if any prelude file fails to load.
func (r *Runner) loadPreludes(basePredeclared starlark.StringDict) (starlark.StringDict, error) {
	if len(r.opts.Preludes) == 0 {
		return basePredeclared, nil
	}

	// Start with base predeclared
	combined := make(starlark.StringDict)
	for k, v := range basePredeclared {
		combined[k] = v
	}

	// Load each prelude file in order
	for _, preludePath := range r.opts.Preludes {
		src, err := os.ReadFile(preludePath)
		if err != nil {
			return nil, fmt.Errorf("reading prelude %s: %w", preludePath, err)
		}

		thread := &starlark.Thread{Name: preludePath, Print: r.capturePrint, Load: r.load}
		r.setupCoverageHook(thread)
		globals, err := r.execFile(thread, preludePath, src, combined)
		if err != nil {
			return nil, fmt.Errorf("executing prelude %s: %w", r.names.Name(preludePath), err)
		}

		// Add prelude globals to combined (later preludes can shadow earlier ones)
		for k, v := range globals {
			combined[k] = v
		}
	}

	return combined, nil
}

// findTestFunctions returns sorted list of test function names.
func (r *Runner) findTestFunctions(globals starlark.StringDict) []string {
	var names []string
	for name, val := range globals {
		if _, ok := val.(*starlark.Function); ok {
			if strings.HasPrefix(name, r.opts.TestPrefix) {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// definesFunction reports whether the file defines a function called name. It
// ignores the test prefix, so metadata stays valid when -prefix selects others.
func definesFunction(globals starlark.StringDict, name string) bool {
	_, ok := globals[name].(*starlark.Function)
	return ok
}

// TestMeta holds metadata for a test function from __test_meta__.
type TestMeta struct {
	// Skip indicates the test should be skipped.
	Skip bool
	// SkipReason is the reason for skipping (optional).
	SkipReason string
	// XFail indicates the test is expected to fail.
	XFail bool
	// XFailReason is the reason for expecting failure (optional).
	XFailReason string
	// Markers is a list of marker names for filtering.
	Markers []string
}

// ExtractTestMeta extracts __test_meta__ from globals.
// Returns a map from test name to metadata. A malformed entry is an error, but
// an unsupported option is ignored.
func ExtractTestMeta(globals starlark.StringDict) (map[string]TestMeta, error) {
	result := make(map[string]TestMeta)
	metaVal, ok := globals["__test_meta__"]
	if !ok {
		return result, nil
	}
	metaDict, ok := metaVal.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("__test_meta__ must be a dict, got %s", metaVal.Type())
	}
	for _, item := range metaDict.Items() {
		testName, ok := starlark.AsString(item[0])
		if !ok {
			return nil, fmt.Errorf("__test_meta__ key must be a test name string, got %s", item[0].Type())
		}
		if !definesFunction(globals, testName) {
			return nil, fmt.Errorf("__test_meta__: unknown test %q", testName)
		}
		options, ok := item[1].(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("__test_meta__[%q] must be a dict, got %s", testName, item[1].Type())
		}
		var meta TestMeta
		var err error
		if meta.Skip, meta.SkipReason, err = flagOrReason(options, "skip"); err != nil {
			return nil, fmt.Errorf("__test_meta__[%q] %w", testName, err)
		}
		if meta.XFail, meta.XFailReason, err = flagOrReason(options, "xfail"); err != nil {
			return nil, fmt.Errorf("__test_meta__[%q] %w", testName, err)
		}
		if markersVal, found, _ := options.Get(starlark.String("markers")); found {
			markers, ok := markersVal.(*starlark.List)
			if !ok {
				return nil, fmt.Errorf("__test_meta__[%q] markers must be a list, got %s", testName, markersVal.Type())
			}
			for idx := 0; idx < markers.Len(); idx++ {
				marker, ok := starlark.AsString(markers.Index(idx))
				if !ok {
					return nil, fmt.Errorf("__test_meta__[%q] marker %d must be a string, got %s", testName, idx, markers.Index(idx).Type())
				}
				meta.Markers = append(meta.Markers, marker)
			}
		}
		result[testName] = meta
	}
	return result, nil
}

// flagOrReason reads an option that is a bool, or a string that sets it and
// gives the reason.
func flagOrReason(options *starlark.Dict, key string) (set bool, reason string, err error) {
	val, found, _ := options.Get(starlark.String(key))
	if !found {
		return false, "", nil
	}
	switch v := val.(type) {
	case starlark.Bool:
		return bool(v), "", nil
	case starlark.String:
		return true, string(v), nil
	}
	return false, "", fmt.Errorf("%s must be a bool or a reason string, got %s", key, val.Type())
}

// matchesMarkerFilter checks if a test matches the marker filter.
// Returns true if no marker filter is set or if the test matches.
func (r *Runner) matchesMarkerFilter(testMeta TestMeta) bool {
	if r.opts.MarkerFilter == "" {
		return true
	}

	filter := r.opts.MarkerFilter
	negate := false

	// Handle "not <marker>" syntax
	if strings.HasPrefix(strings.ToLower(filter), "not ") {
		negate = true
		filter = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(filter), "not "))
	}

	// Check if the test has the marker
	hasMarker := false
	for _, m := range testMeta.Markers {
		if strings.EqualFold(m, filter) {
			hasMarker = true
			break
		}
	}

	if negate {
		return !hasMarker
	}
	return hasMarker
}

// matchesFilter checks if a test name matches the current filter options.
func (r *Runner) matchesFilter(name string) bool {
	// A ::name selector narrows the run; -k then applies on top of it.
	if len(r.opts.TestNames) > 0 {
		base := name
		if i := strings.IndexByte(name, '['); i >= 0 {
			base = name[:i] // parametrized: test_x[case] matches test_x
		}
		selected := false
		for _, allowed := range r.opts.TestNames {
			if name == allowed || base == allowed {
				selected = true
				break
			}
		}
		if !selected {
			return false
		}
	}

	// Check Filter pattern (from -k flag)
	if r.opts.Filter == "" {
		return true
	}

	filter := r.opts.Filter

	// Handle "not <pattern>" syntax
	negate := false
	if strings.HasPrefix(strings.ToLower(filter), "not ") {
		negate = true
		filter = strings.TrimSpace(filter[len("not "):])
	}

	// Simple substring match (case-insensitive)
	matches := strings.Contains(strings.ToLower(name), strings.ToLower(filter))

	if negate {
		return !matches
	}
	return matches
}

// runSingleTest executes one test function with setup/teardown.
func (r *Runner) runSingleTest(
	_ *starlark.Thread,
	name string,
	filename string,
	testFn *starlark.Function,
	setupFn *starlark.Function,
	teardownFn *starlark.Function,
	_ starlark.StringDict,
	fixtureRegistry *FixtureRegistry,
) (result TestResult) {
	result = TestResult{Name: name}
	start := time.Now()

	// Create a fresh thread for this test
	var output captureBuffer
	testThread := &starlark.Thread{Name: name, Print: output.print, Load: r.load}
	defer r.cancelThreadOnContext(testThread)()
	defer func() { result.Output = output.String() }()

	// Enable coverage collection for this test thread
	r.setupCoverageHook(testThread)

	// Set up snapshot manager in thread local storage
	if r.snapshot != nil {
		r.snapshot.SetContext(filename, name)
		testThread.SetLocal(SnapshotManagerKey, r.snapshot)
	}

	// Set up timeout cancellation if configured
	var timer *time.Timer
	if r.opts.Timeout > 0 {
		timer = time.AfterFunc(r.opts.Timeout, func() {
			testThread.Cancel(fmt.Sprintf("test timeout after %s", r.opts.Timeout))
		})
		defer timer.Stop()
	}

	// Run setup if present
	if setupFn != nil {
		_, err := starlark.Call(testThread, setupFn, nil, nil)
		if err != nil {
			result.Error = fmt.Errorf("setup failed: %w", err)
			result.Duration = time.Since(start)
			return result
		}
	}

	defer r.runTeardown(&result, teardownFn, filename, name, start, &output)

	// Resolve fixture arguments for the test function
	var args starlark.Tuple
	var kwargs []starlark.Tuple
	if fixtureRegistry != nil && testFn.NumParams() > 0 {
		var err error
		args, kwargs, err = fixtureRegistry.ResolveArgs(testThread, testFn)
		if err != nil {
			result.Error = err
			result.Duration = time.Since(start)
			return result
		}
	}

	// Run the test with fixture arguments
	_, err := starlark.Call(testThread, testFn, args, kwargs)
	if err != nil {
		result.Error = err
		result.bodyFailed = true
	} else {
		result.Passed = true
	}

	result.Duration = time.Since(start)
	return result
}

// runTeardown uses a fresh thread so a cancelled test cannot suppress cleanup.
func (r *Runner) runTeardown(result *TestResult, fn *starlark.Function, filename, name string, start time.Time, output *captureBuffer) {
	defer func() { result.Duration = time.Since(start) }()
	if fn == nil {
		return
	}
	thread := &starlark.Thread{Name: name + " teardown", Print: output.print, Load: r.load}
	r.setupCoverageHook(thread)
	if r.snapshot != nil {
		r.snapshot.SetContext(filename, name)
		thread.SetLocal(SnapshotManagerKey, r.snapshot)
	}
	timeout := r.opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	timer := time.AfterFunc(timeout, func() { thread.Cancel(fmt.Sprintf("teardown timeout after %s", timeout)) })
	defer timer.Stop()
	if _, err := starlark.Call(thread, fn, nil, nil); err != nil {
		result.Error = errors.Join(result.Error, fmt.Errorf("teardown failed: %w", err))
		result.Passed = false
		result.bodyFailed = false
	}
}

// paramCase represents a single test case from __test_params__.
type paramCase struct {
	name     string         // Case name (from "name" key or index)
	caseDict *starlark.Dict // The full case dictionary
}

// virtualName returns the virtual test name for this case.
// Format: test_name[case_name]
func (pc *paramCase) virtualName(testName string) string {
	return fmt.Sprintf("%s[%s]", testName, pc.name)
}

// ParameterizedTests reports the functions that must run once per declared case.
func ParameterizedTests(globals starlark.StringDict) (map[string]bool, error) {
	cases, err := extractTestParams(globals)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(cases))
	for name := range cases {
		names[name] = true
	}
	return names, nil
}

// extractTestParams extracts __test_params__ from globals.
// Returns a map from test function name to list of parameter cases.
func extractTestParams(globals starlark.StringDict) (map[string][]paramCase, error) {
	result := make(map[string][]paramCase)
	paramsVal, ok := globals["__test_params__"]
	if !ok {
		return result, nil
	}
	paramsDict, ok := paramsVal.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("__test_params__ must be a dict, got %s", paramsVal.Type())
	}
	for _, item := range paramsDict.Items() {
		testName, ok := starlark.AsString(item[0])
		if !ok {
			return nil, fmt.Errorf("__test_params__ key must be a test name string, got %s", item[0].Type())
		}
		if !definesFunction(globals, testName) {
			return nil, fmt.Errorf("__test_params__: unknown test %q", testName)
		}
		casesList, ok := item[1].(*starlark.List)
		if !ok {
			return nil, fmt.Errorf("__test_params__[%q] must be a list, got %s", testName, item[1].Type())
		}
		if casesList.Len() == 0 {
			return nil, fmt.Errorf("__test_params__[%q] has an empty case list", testName)
		}
		seen := make(map[string]bool, casesList.Len())
		for idx := 0; idx < casesList.Len(); idx++ {
			caseVal := casesList.Index(idx)
			caseDict, ok := caseVal.(*starlark.Dict)
			if !ok {
				return nil, fmt.Errorf("__test_params__[%q] case %d must be a dict, got %s", testName, idx, caseVal.Type())
			}
			caseName := fmt.Sprintf("%d", idx)
			if nameVal, found, _ := caseDict.Get(starlark.String("name")); found {
				name, ok := starlark.AsString(nameVal)
				if !ok || name == "" {
					return nil, fmt.Errorf("__test_params__[%q] case %d name must be a nonempty string", testName, idx)
				}
				caseName = name
			}
			if seen[caseName] {
				return nil, fmt.Errorf("__test_params__[%q] has duplicate case name %q", testName, caseName)
			}
			seen[caseName] = true
			result[testName] = append(result[testName], paramCase{name: caseName, caseDict: caseDict})
		}
	}
	return result, nil
}

// runParametrizedTest executes a parametrized test with the given case.
func (r *Runner) runParametrizedTest(
	_ *starlark.Thread,
	name string,
	filename string,
	testFn *starlark.Function,
	setupFn *starlark.Function,
	teardownFn *starlark.Function,
	_ starlark.StringDict,
	fixtureRegistry *FixtureRegistry,
	caseDict *starlark.Dict,
) (result TestResult) {
	result = TestResult{Name: name}
	start := time.Now()

	// Create a fresh thread for this test
	var output captureBuffer
	testThread := &starlark.Thread{Name: name, Print: output.print, Load: r.load}
	defer r.cancelThreadOnContext(testThread)()
	defer func() { result.Output = output.String() }()

	// Enable coverage collection for this test thread
	r.setupCoverageHook(testThread)

	// Set up snapshot manager in thread local storage
	if r.snapshot != nil {
		r.snapshot.SetContext(filename, name)
		testThread.SetLocal(SnapshotManagerKey, r.snapshot)
	}

	// Set up timeout cancellation if configured
	var timer *time.Timer
	if r.opts.Timeout > 0 {
		timer = time.AfterFunc(r.opts.Timeout, func() {
			testThread.Cancel(fmt.Sprintf("test timeout after %s", r.opts.Timeout))
		})
		defer timer.Stop()
	}

	// Run setup if present
	if setupFn != nil {
		_, err := starlark.Call(testThread, setupFn, nil, nil)
		if err != nil {
			result.Error = fmt.Errorf("setup failed: %w", err)
			result.Duration = time.Since(start)
			return result
		}
	}

	defer r.runTeardown(&result, teardownFn, filename, name, start, &output)

	// For parametrized tests, the case dict is passed as the first argument
	args := starlark.Tuple{caseDict}
	var kwargs []starlark.Tuple

	// The first named positional parameter takes the case dict. Without one it
	// goes to *args, or the call fails.
	positional := testFn.NumParams() - testFn.NumKwonlyParams()
	if testFn.HasVarargs() {
		positional--
	}
	if testFn.HasKwargs() {
		positional--
	}

	// Resolve the other parameters from the fixture registry
	if fixtureRegistry != nil {
		fixtureArgs, fixtureKwargs, err := resolveFunctionArgs(testThread, testFn, fixtureRegistry, min(positional, 1))
		if err != nil {
			result.Error = err
			result.Duration = time.Since(start)
			return result
		}
		args = append(args, fixtureArgs...)
		kwargs = fixtureKwargs
	}

	// Run the test with the case dict as argument
	_, err := starlark.Call(testThread, testFn, args, kwargs)
	if err != nil {
		result.Error = err
		// The body never ran if the function cannot take the case dict.
		result.bodyFailed = positional > 0 || testFn.HasVarargs()
	} else {
		result.Passed = true
	}

	result.Duration = time.Since(start)
	return result
}

// DiscoverTests finds test functions in a file without executing it.
func DiscoverTests(filename string, src []byte, prefix string) ([]string, error) {
	if prefix == "" {
		prefix = "test_"
	}

	// Parse the file
	f, err := syntax.Parse(filename, source.WithoutBOM(src), 0)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", filename, err)
	}

	// Find function definitions
	var tests []string
	for _, stmt := range f.Stmts {
		if def, ok := stmt.(*syntax.DefStmt); ok {
			if strings.HasPrefix(def.Name.Name, prefix) {
				tests = append(tests, def.Name.Name)
			}
		}
	}

	sort.Strings(tests)
	return tests, nil
}

// cancelThreadOnContext does not apply to the separate teardown thread, which
// remains bounded by its own timeout and can release test resources.
func (r *Runner) cancelThreadOnContext(thread *starlark.Thread) func() {
	ctx := r.ctx
	if ctx == nil {
		return func() {}
	}
	stop := context.AfterFunc(ctx, func() { thread.Cancel(ctx.Err().Error()) })
	return func() { stop() }
}
