package skytest

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/reportpath"
	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/skyconfig/loader"
	"github.com/albertocavalcante/sky/internal/starlark/coverage"
	"github.com/albertocavalcante/sky/internal/starlark/testconfig"
	"github.com/albertocavalcante/sky/internal/starlark/tester"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK     = 0
	exitFailed = 1
	exitError  = 2
)

// stringSliceFlag allows a flag to be specified multiple times.
type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ", ")
}

func (s *stringSliceFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// Run executes skytest with the given arguments.
// Returns exit code.
func Run(args []string) int {
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing.
func RunWithIO(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	var (
		jsonFlag            bool
		junitFlag           bool
		markdownFlag        bool
		githubFlag          bool
		versionFlag         bool
		verboseFlag         bool
		recursiveFlag       bool
		prefixFlag          string
		durationFlag        bool
		coverageFlag        bool
		coverageSourceFlag  bool
		coverageOut         string
		coverageRepoFlags   stringSliceFlag
		coverageJSONVersion int
		filterFlag          string
		markerFilter        string
		preludeFlags        stringSliceFlag
		stubsFlags          stringSliceFlag
		repoFlags           = repoFlag{}
		timeoutFlag         time.Duration
		bailFlag            bool
		updateSnapshotsFlag bool
		watchFlag           bool
		affectedOnlyFlag    bool
		parallelFlag        string
		configFlag          string
		configTimeoutFlag   time.Duration
		allowEmptyFlag      bool
	)

	fs := flag.NewFlagSet("skytest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&jsonFlag, "json", false, "output results as JSON")
	fs.BoolVar(&junitFlag, "junit", false, "output results as JUnit XML")
	fs.BoolVar(&markdownFlag, "markdown", false, "output results as GitHub-flavored Markdown (for $GITHUB_STEP_SUMMARY)")
	fs.BoolVar(&githubFlag, "github", false, "output GitHub workflow commands for native PR annotations")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.BoolVar(&verboseFlag, "v", false, "verbose output")
	fs.BoolVar(&recursiveFlag, "r", false, "search directories recursively")
	fs.StringVar(&prefixFlag, "prefix", "", "test function prefix (default: from config or test_)")
	fs.BoolVar(&durationFlag, "duration", false, "show test durations")
	fs.BoolVar(&allowEmptyFlag, "allow-empty", false, "do not fail when -k/-m matches no test (for example in a CI shard)")
	fs.StringVar(&filterFlag, "k", "", "filter tests by name pattern (supports 'not' prefix)")
	fs.StringVar(&markerFilter, "m", "", "filter tests by marker (supports 'not' prefix, e.g., '-m slow', '-m \"not slow\"')")
	fs.Var(&stubsFlags, "stubs", "Starlark `FILE` with stand-ins for host functions, visible in tests and in loaded files (can be specified multiple times)")
	fs.Var(&preludeFlags, "prelude", "prelude file to load before tests (can be specified multiple times)")
	fs.Var(repoFlags, "repo", "map a repository `NAME=DIR` so that @NAME//pkg:file loads from the local directory DIR (can be specified multiple times)")
	fs.DurationVar(&timeoutFlag, "timeout", 0, "timeout per test (0 disables; default: from config or 30s)")
	fs.BoolVar(&bailFlag, "bail", false, "stop on first test failure")
	fs.BoolVar(&bailFlag, "x", false, "stop on first test failure (short for --bail)")
	// Coverage collection needs the statement markers of the starlark-go-x fork.
	fs.BoolVar(&coverageFlag, "coverage", false, "collect coverage data (EXPERIMENTAL)")
	fs.BoolVar(&coverageSourceFlag, "coverage-source", false, "include compiled source in coverage JSON (requires coverage)")
	fs.StringVar(&coverageOut, "coverprofile", "", "coverage output file (default: from config or coverage.json)")
	fs.Var(&coverageRepoFlags, "coverage-repo", "include the files of the mapped repository `NAME` in coverage (can be specified multiple times)")
	fs.IntVar(&coverageJSONVersion, "coverage-json-version", 2, "coverage JSON schema: 1 (legacy map) or 2 (shared report)")
	fs.BoolVar(&updateSnapshotsFlag, "update-snapshots", false, "update snapshots instead of comparing")
	fs.BoolVar(&updateSnapshotsFlag, "u", false, "update snapshots (short for --update-snapshots)")
	fs.BoolVar(&watchFlag, "watch", false, "watch for file changes and re-run tests")
	fs.BoolVar(&watchFlag, "w", false, "watch mode (short for --watch)")
	fs.BoolVar(&affectedOnlyFlag, "affected-only", false, "in watch mode, only run tests affected by changes")
	fs.StringVar(&parallelFlag, "j", "", "number of parallel test files (auto, 1-N)")
	fs.StringVar(&configFlag, "config", "", "config file path (config.sky, sky.star, or sky.toml)")
	fs.DurationVar(&configTimeoutFlag, "config-timeout", loader.DefaultStarlarkTimeout, "timeout for Starlark config execution")

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skytest [flags] <paths...>")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Starlark test runner.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Discovers and runs test functions in Starlark files.")
		cli.Writeln(stderr, "Test files match: *_test.star, test_*.star")
		cli.Writeln(stderr, "Test functions match: test_* prefix (configurable)")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Features:")
		cli.Writeln(stderr, "  - Built-in assert module (assert.eq, assert.true, etc.)")
		cli.Writeln(stderr, "  - Per-file setup() and teardown() functions")
		cli.Writeln(stderr, "  - Multiple output formats (text, JSON, JUnit, Markdown)")
		cli.Writeln(stderr, "  - Test filtering with -k flag")
		cli.Writeln(stderr, "  - Prelude files for shared helpers (--prelude)")
		cli.Writeln(stderr, "  - Label loads from the repository root and local directories (--repo)")
		cli.Writeln(stderr, "  - Per-test timeouts (--timeout)")
		cli.Writeln(stderr, "  - Fail-fast mode (--bail / -x)")
		cli.Writeln(stderr, "  - Parallel test execution (-j)")
		cli.Writeln(stderr, "  - Watch mode for continuous testing (--watch / -w)")
		cli.Writeln(stderr, "  - Coverage collection (EXPERIMENTAL, requires starlark-go-x)")
		cli.Writeln(stderr, "  - Unified configuration via config.sky, sky.star, or sky.toml")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Examples:")
		cli.Writeln(stderr, "  skytest .                       # Run tests in current directory")
		cli.Writeln(stderr, "  skytest -r .                    # Run tests recursively")
		cli.Writeln(stderr, "  skytest test.star               # Run specific test file")
		cli.Writeln(stderr, "  skytest -k parse                # Run tests containing 'parse'")
		cli.Writeln(stderr, "  skytest -k 'not slow'           # Exclude tests containing 'slow'")
		cli.Writeln(stderr, "  skytest test.star::test_foo     # Run specific test function")
		cli.Writeln(stderr, "  skytest --prelude=helpers.star  # Load prelude before tests")
		cli.Writeln(stderr, "  skytest --stubs=bazel_stubs.star . # Test .bzl files that use rule() or provider()")
		cli.Writeln(stderr, "  skytest --repo=dep=../dep .     # Load @dep//... from ../dep")
		cli.Writeln(stderr, "  skytest --timeout=10s           # Set test timeout")
		cli.Writeln(stderr, "  skytest --timeout=0             # Disable timeouts")
		cli.Writeln(stderr, "  skytest --bail                  # Stop on first failure")
		cli.Writeln(stderr, "  skytest -x                      # Stop on first failure (short)")
		cli.Writeln(stderr, "  skytest -json tests/            # JSON output")
		cli.Writeln(stderr, "  skytest -junit tests/ > out.xml # JUnit output for CI")
		cli.Writeln(stderr, "  skytest -markdown tests/ >> $GITHUB_STEP_SUMMARY  # Markdown for GitHub")
		cli.Writeln(stderr, "  skytest -github tests/          # GitHub native annotations (PR comments)")
		cli.Writeln(stderr, "  skytest --watch tests/          # Watch mode, re-run on changes")
		cli.Writeln(stderr, "  skytest -w --affected-only .    # Watch, only run affected tests")
		cli.Writeln(stderr, "  skytest -j auto tests/          # Run tests in parallel (auto-detect CPUs)")
		cli.Writeln(stderr, "  skytest -j 4 tests/             # Run tests with 4 parallel workers")
		cli.Writeln(stderr, "  skytest --config=config.sky     # Use specific config file")
		cli.Writeln(stderr, "  SKY_CONFIG=path/to/config.sky   # Config via environment variable")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Configuration:")
		cli.Writeln(stderr, "  Config resolution order:")
		cli.Writeln(stderr, "    1. --config flag (if specified)")
		cli.Writeln(stderr, "    2. SKY_CONFIG environment variable (if set)")
		cli.Writeln(stderr, "    3. Walk up directories looking for: config.sky, sky.star, sky.toml")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "  Only one config file may exist per directory. CLI flags override config.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "  sky.toml example:")
		cli.Writeln(stderr, "    [test]")
		cli.Writeln(stderr, "    timeout = \"60s\"")
		cli.Writeln(stderr, "    parallel = \"auto\"")
		cli.Writeln(stderr, "    prelude = [\"test/helpers.star\"]")
		cli.Writeln(stderr, "    [test.repos]")
		cli.Writeln(stderr, "    bazel_skylib = \"third_party/bazel_skylib\"")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "  config.sky example (dynamic):")
		cli.Writeln(stderr, "    def configure():")
		cli.Writeln(stderr, "        ci = getenv(\"CI\", \"\") != \"\"")
		cli.Writeln(stderr, "        return {")
		cli.Writeln(stderr, "            \"test\": {")
		cli.Writeln(stderr, "                \"timeout\": \"120s\" if ci else \"30s\",")
		cli.Writeln(stderr, "                \"parallel\": \"1\" if ci else \"auto\",")
		cli.Writeln(stderr, "            },")
		cli.Writeln(stderr, "        }")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Assert module:")
		cli.Writeln(stderr, "  assert.eq(a, b, msg=None)       # Assert a == b")
		cli.Writeln(stderr, "  assert.ne(a, b, msg=None)       # Assert a != b")
		cli.Writeln(stderr, "  assert.true(cond, msg=None)     # Assert cond is truthy")
		cli.Writeln(stderr, "  assert.false(cond, msg=None)    # Assert cond is falsy")
		cli.Writeln(stderr, "  assert.contains(c, item)        # Assert item in c")
		cli.Writeln(stderr, "  assert.fails(fn, pattern=None)  # Assert fn() raises error")
		cli.Writeln(stderr, "  assert.lt(a, b), assert.le(a, b), assert.gt(a, b), assert.ge(a, b)")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skytest %s\n", version.String())
		return exitOK
	}

	if watchFlag {
		for _, format := range []struct {
			name    string
			enabled bool
		}{{"json", jsonFlag}, {"junit", junitFlag}, {"markdown", markdownFlag}} {
			if format.enabled {
				cli.Writef(stderr, "skytest: run --%s without --watch to produce a single report\n", format.name)
				return exitError
			}
		}
	}

	if err := ctx.Err(); err != nil && !watchFlag {
		writeRunError(stderr, err)
		return exitError
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if timeoutFlag < 0 || configTimeoutFlag < 0 {
		cli.Writeln(stderr, "skytest: timeouts must be nonnegative")
		return exitError
	}
	var cfg *skyconfig.Config
	configPath := configFlag
	if configFlag != "" {
		var err error
		cfg, err = loader.LoadConfigWithTimeout(configFlag, configTimeoutFlag)
		if err != nil {
			cli.Writef(stderr, "skytest: %v\n", err)
			return exitError
		}
	} else {
		var err error
		cfg, configPath, err = loader.DiscoverConfigWithTimeout("", configTimeoutFlag)
		if err != nil {
			cli.Writef(stderr, "skytest: %v\n", err)
			return exitError
		}
		if configPath != "" && verboseFlag {
			cli.Writef(stderr, "skytest: using config %s\n", configPath)
		}
	}

	if coverageJSONVersion != 1 && coverageJSONVersion != 2 {
		cli.Writef(stderr, "skytest: unsupported coverage JSON version %d\n", coverageJSONVersion)
		return exitError
	}

	// Apply config defaults, then CLI overrides
	// Timeout: CLI > config > default (30s)
	effectiveTimeout := cfg.Test.Timeout.Duration
	if effectiveTimeout == 0 && !cfg.Test.Timeout.Set {
		effectiveTimeout = 30 * time.Second
	}
	// An explicit --timeout (including 0, which disables timeouts) wins.
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			effectiveTimeout = timeoutFlag
		}
	})

	// Parallel: CLI > config > default (empty = sequential)
	effectiveParallel := cfg.Test.Parallel
	if visited["j"] {
		effectiveParallel = parallelFlag
		if !validParallelism(parallelFlag) || parallelFlag == "" {
			cli.Writef(stderr, "skytest: invalid -j value %q (expected auto or a positive integer)\n", parallelFlag)
			return exitError
		}
	}
	if !validParallelism(effectiveParallel) {
		cli.Writef(stderr, "skytest: invalid parallel value %q (expected auto or a positive integer)\n", effectiveParallel)
		return exitError
	}

	// Prefix: CLI > config > default (test_)
	effectivePrefix := cfg.Test.Prefix
	if effectivePrefix == "" {
		effectivePrefix = "test_"
	}
	if prefixFlag != "" {
		effectivePrefix = prefixFlag
	}

	// Config paths are relative to the config file, while command-line paths
	// remain relative to the caller's working directory.
	configDir := ""
	if configPath != "" {
		configDir = filepath.Dir(configPath)
	}
	effectivePreludes := skyconfig.MergeTestFiles(configPath, cfg.Test.Prelude, preludeFlags)
	effectiveStubs := skyconfig.MergeTestFiles(configPath, cfg.Test.Stubs, stubsFlags)
	loads, err := testconfig.ResolveLoadOptions(cfg.Test.Repos, configDir, repoFlags)
	if err != nil {
		cli.Writef(stderr, "skytest: %v\n", err)
		return exitError
	}

	coverageRepos := slices.Concat(cfg.Test.Coverage.Repos, coverageRepoFlags)
	for _, name := range coverageRepos {
		if _, ok := loads.Repos[name]; !ok {
			cli.Writef(stderr, "skytest: coverage repository %q has no mapping; add -repo %s=DIR or test.repos\n", name, name)
			return exitError
		}
	}

	// FailFast: CLI > config
	effectiveFailFast := cfg.Test.FailFast
	if visited["bail"] || visited["x"] {
		effectiveFailFast = bailFlag
	}

	// Verbose: CLI > config
	effectiveVerbose := cfg.Test.Verbose
	if visited["v"] {
		effectiveVerbose = verboseFlag
	}

	// Coverage: CLI > config
	effectiveCoverage := cfg.Test.Coverage.Enabled
	if visited["coverage"] {
		effectiveCoverage = coverageFlag
	}

	if coverageSourceFlag && !effectiveCoverage {
		cli.Writeln(stderr, "skytest: -coverage-source requires coverage to be enabled")
		return exitError
	}

	// Coverage threshold: only from config (there is no flag).
	failUnder := cfg.Test.Coverage.FailUnder
	if err := skyconfig.ValidateCoverageThreshold(failUnder); err != nil {
		cli.Writef(stderr, "skytest: coverage.fail_under: %v\n", err)
		return exitError
	}

	// Coverage output: CLI > config > default
	effectiveCoverageOut := cfg.Test.Coverage.Output
	if effectiveCoverageOut == "" {
		effectiveCoverageOut = "coverage.json"
	}
	if coverageOut != "" {
		effectiveCoverageOut = coverageOut
	}

	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}

	// Parse paths for :: syntax (path::test_name).
	cleanPaths, selectors, err := parseSelectors(paths)
	if err != nil {
		cli.Writef(stderr, "skytest: %v\n", err)
		return exitError
	}

	// Discover test files
	var onSkip func(string)
	if effectiveVerbose {
		onSkip = func(dir string) { cli.Writef(stderr, "skytest: skipping directory %s\n", dir) }
	}
	files, err := tester.ExpandPathsFunc(cleanPaths, nil, recursiveFlag, onSkip)
	if err != nil {
		cli.Writef(stderr, "skytest: %v\n", err)
		return exitError
	}

	if err := ctx.Err(); err != nil && !watchFlag {
		writeRunError(stderr, err)
		return exitError
	}

	if len(files) == 0 {
		cli.Writeln(stderr, "skytest: no test files found")
		return exitError
	}

	// Create base options for runners
	opts := tester.DefaultOptions()
	opts.TestPrefix = effectivePrefix
	opts.Verbose = effectiveVerbose
	opts.Coverage = effectiveCoverage
	opts.CoverageSource = coverageSourceFlag
	opts.Filter = filterFlag
	opts.MarkerFilter = markerFilter
	opts.Preludes = effectivePreludes
	opts.Stubs = effectiveStubs
	opts.Loads = loads
	opts.CoverageRepos = coverageRepos
	opts.Timeout = effectiveTimeout
	opts.FailFast = effectiveFailFast
	opts.UpdateSnapshots = updateSnapshotsFlag

	// Create a single runner for coverage reporting (if enabled)
	// Note: We create per-file runners for execution to support :: syntax,
	// but use a single runner to aggregate coverage data.
	// The collector is shared with every per-file runner (opts is copied by
	// value but the collector is a pointer), so the report reflects the tests
	// that actually ran. A stale report from an earlier run is removed up
	// front so a failed or empty collection can never be mistaken for fresh
	// data by a consumer such as sky-ci.
	var coverageRunner *tester.Runner
	// Watch mode never finishes a run, so it cannot enforce a threshold:
	// refuse the combination rather than exit 0 with the gate skipped.
	if watchFlag && effectiveCoverage && failUnder > 0 {
		cli.Writef(stderr, "skytest: coverage.fail_under=%.1f cannot be enforced with --watch; drop --watch or the threshold\n", failUnder)
		return exitError
	}
	// Watch mode does not publish a coverage report on reruns. Reject the
	// unsupported combination before touching an existing report.
	if watchFlag && effectiveCoverage {
		cli.Writeln(stderr, "skytest: --coverage is not supported with --watch")
		return exitError
	}
	coverageMode := os.FileMode(0o666) // umask applies to a new report
	hadStaleReport := false
	if effectiveCoverage {
		opts.CoverageCollector = coverage.NewCollector()
		coverageRunner = tester.New(opts)
		// Remember the stale report's permissions so the fresh one keeps them.
		// A directory is never a stale report: os.Remove would delete an empty
		// one and the write would then replace it with a file.
		if fi, err := os.Stat(effectiveCoverageOut); err == nil {
			if fi.IsDir() {
				cli.Writef(stderr, "skytest: coverage file %s is a directory\n", effectiveCoverageOut)
				return exitError
			}
			coverageMode = fi.Mode().Perm()
			hadStaleReport = true
		}
		if err := os.Remove(effectiveCoverageOut); err != nil && !os.IsNotExist(err) {
			cli.Writef(stderr, "skytest: removing stale coverage file %s: %v\n", effectiveCoverageOut, err)
			return exitError
		}
	}

	// Select reporter
	var reporter tester.Reporter
	switch {
	case jsonFlag:
		reporter = &tester.JSONReporter{}
	case junitFlag:
		reporter = &tester.JUnitReporter{}
	case markdownFlag:
		reporter = &tester.MarkdownReporter{}
	case githubFlag:
		reporter = &tester.GitHubReporter{}
	default:
		reporter = &tester.TextReporter{
			Verbose:      effectiveVerbose,
			ShowDuration: durationFlag,
		}
	}

	selection := selectionInput{
		Files: files, Paths: cleanPaths, Selectors: selectors, Filter: filterFlag, Marker: markerFilter,
		Recursive: recursiveFlag, AllowEmpty: allowEmptyFlag,
	}

	// Watch mode cancellation is a graceful stop, after validating flags and coverage.
	if watchFlag {
		if ctx.Err() != nil {
			return exitOK
		}
		return runWatchMode(ctx, files, opts, selection, reporter, affectedOnlyFlag, stdout, stderr)
	}

	// Determine parallelism level
	workers := parseParallelism(effectiveParallel)

	// Run tests (parallel or sequential)
	var result *tester.RunResult
	var runErr error
	if workers > 1 && len(files) > 1 {
		result, runErr = runParallel(ctx, files, workers, opts, selectors, reporter, stdout, stderr)
	} else {
		result, runErr = runSequential(ctx, files, opts, selectors, reporter, stdout, stderr)
	}

	if runErr != nil {
		writeRunError(stderr, runErr)
		return exitError
	}

	if err := ctx.Err(); err != nil {
		writeRunError(stderr, err)
		return exitError
	}

	// Write coverage output before the summary: `skytest -json -coverage |
	// sky-ci` treats the end of the JSON as "run complete", so the coverage
	// file must already be fully on disk by then.
	coverageErr := false
	if effectiveCoverage && coverageRunner != nil {
		// A stale report's exact mode is applied to the temp file before the
		// rename (no umask, no path-based chmod that could follow a symlink).
		if err := writeCoverageReportVersion(coverageRunner, effectiveCoverageOut, coverageMode, hadStaleReport, stderr, coverageJSONVersion); err != nil {
			// The report was explicitly requested, so a missing one must
			// fail the run (after the summary, so test output is not lost).
			cli.Writef(stderr, "skytest: coverage: %v\n", err)
			coverageErr = true
		}
	}

	if err := ctx.Err(); err != nil {
		writeRunError(stderr, err)
		return exitError
	}

	// Report summary
	reporter.ReportSummary(stdout, result)

	fileErrors := 0
	for _, file := range result.Files {
		if err := fileErrorOf(file); err != nil {
			writeRunError(stderr, err)
			fileErrors++
		}
	}

	// A requested selection that ran nothing is an error, not a pass: a typo
	// in a test name or -k pattern must not look like a green run.
	selectionErr := reportSelection(result, selection, stderr)

	// Enforce coverage.fail_under after the report is on disk, with the same
	// contract as sky-ci --coverage-threshold: exit 2 when the threshold
	// cannot be evaluated, exit 1 when coverage is below it.
	gateCode := exitOK
	if failUnder > 0 {
		var measured *coverage.Report
		if coverageRunner != nil {
			measured = coverageRunner.CoverageReport()
		}
		gateCode = checkCoverageThreshold(measured, failUnder, effectiveCoverage, stderr)
	}

	if _, failed, _ := result.Summary(); failed > fileErrors {
		return exitFailed
	}
	if fileErrors > 0 || selectionErr || coverageErr {
		return exitError
	}
	return gateCode
}

// reportSelection prints the problems and notes from checkSelection and
// returns true if there was a problem.
func reportSelection(result *tester.RunResult, in selectionInput, stderr io.Writer) bool {
	problems, notes := checkSelection(result, in)
	for _, n := range notes {
		cli.Writef(stderr, "skytest: %s\n", n)
	}
	for _, p := range problems {
		cli.Writef(stderr, "skytest: %s\n", p)
	}
	return len(problems) > 0
}

func writeRunError(w io.Writer, err error) {
	text := strings.ReplaceAll(tester.FormatError(err), "##[", `#\x23[`)
	text = strings.ReplaceAll(text, "\r", `\r`)
	for _, line := range strings.Split(text, "\n") {
		cli.Writef(w, "skytest: %s\n", line)
	}
}

// checkCoverageThreshold compares measured coverage with coverage.fail_under.
// Like sky-ci, a report with no measured lines is "unavailable", not 100%.
func checkCoverageThreshold(report *coverage.Report, threshold float64, enabled bool, stderr io.Writer) int {
	if !enabled {
		cli.Writef(stderr, "skytest: warning: coverage.fail_under=%.1f is set but coverage is not enabled (use -coverage); threshold not enforced\n", threshold)
		return exitOK
	}
	if report == nil || report.TotalLines <= 0 {
		cli.Writef(stderr, "skytest: coverage.fail_under=%.1f set but coverage unavailable: no lines were measured\n", threshold)
		return exitError
	}
	// Exact comparison: float arithmetic rounds 57/100 and 161/250 at 64.4.
	if !skyconfig.CoverageMeets(report.CoveredLines, report.TotalLines, threshold) {
		pct := float64(report.CoveredLines) / float64(report.TotalLines) * 100
		cli.Writef(stderr, "skytest: coverage %.1f%% is below threshold %.1f%%\n", pct, threshold)
		return exitFailed
	}
	return exitOK
}

func writeCoverageReportVersion(runner *tester.Runner, outPath string, perm os.FileMode, exact bool, stderr io.Writer, version int) error {
	report := runner.CoverageReport()
	if report != nil && report.TotalLines == 0 {
		// Written for tooling that inspects it, but total_lines is 0: consumers
		// (sky-ci) treat that as "no coverage data", not as 100%.
		cli.Writeln(stderr, "skytest: coverage: no lines were measured; report has total_lines=0")
	}
	if report == nil {
		cli.Writeln(stderr, "skytest: coverage: no data collected")
		return nil
	}

	// Marshal to JSON
	var payload any = coverageJSON(report)
	if version == 2 {
		payload = coverage.NewJSONReport(report)
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling coverage: %w", err)
	}

	// Write to a unique temp file and rename so readers never see a partial report.
	writeFile := atomicfile.Write
	if exact {
		writeFile = atomicfile.WriteExact
	}
	if err := writeFile(outPath, data, perm); err != nil {
		return fmt.Errorf("writing %s: %w", outPath, err)
	}

	cli.Writef(stderr, "skytest: coverage written to %s\n", outPath)
	return nil
}

// coverageJSONOutput represents the top-level JSON coverage output.
// Uses snake_case keys for consistency with internal/starlark/coverage/reporter.go.
type coverageJSONOutput struct {
	Files        map[string]coverageFileJSON `json:"files"`
	TotalLines   int                         `json:"total_lines"`
	CoveredLines int                         `json:"covered_lines"`
	Percentage   float64                     `json:"percentage"`
}

// coverageFileJSON represents per-file coverage data in JSON output.
type coverageFileJSON struct {
	Lines  map[int]int `json:"lines"`
	Source string      `json:"source,omitempty"`
}

// coverageJSON converts a coverage.Report to a JSON-serializable structure.
func coverageJSON(r *coverage.Report) coverageJSONOutput {
	files := make(map[string]coverageFileJSON)
	for path, fc := range r.Files {
		files[path] = coverageFileJSON{
			Lines:  fc.Lines.Hits,
			Source: fc.Source,
		}
	}
	return coverageJSONOutput{
		Files:        files,
		TotalLines:   r.TotalLines,
		CoveredLines: r.CoveredLines,
		Percentage:   r.Percentage(),
	}
}

// runWatchMode runs tests in watch mode, re-running on file changes.
func runWatchMode(
	ctx context.Context,
	files []string,
	opts tester.Options,
	sel selectionInput,
	reporter tester.Reporter,
	affectedOnly bool,
	stdout, stderr io.Writer,
) int {
	watchCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Get root directory for watching
	cwd, err := os.Getwd()
	if err != nil {
		cli.Writef(stderr, "skytest: getting working directory: %v\n", err)
		return exitError
	}

	// Create watcher
	watcher, err := tester.NewWatcher(cwd)
	if err != nil {
		cli.Writef(stderr, "skytest: creating watcher: %v\n", err)
		return exitError
	}
	defer func() { _ = watcher.Close() }()

	watcher.SetLoads(opts.Loads)

	// Stubs and preludes run before every test, so editing one reruns them all.
	if err := watcher.SetPreludes(slices.Concat(opts.Stubs, opts.Preludes)); err != nil {
		cli.Writef(stderr, "skytest: watching stubs and preludes: %v\n", err)
	}

	// Add all test files to the watcher
	for _, file := range files {
		if err := watcher.Add(file); err != nil {
			cli.Writef(stderr, "skytest: watching %s: %v\n", file, err)
		}
	}

	if len(sel.Paths) > 0 {
		watcher.SetDiscovery(sel.Paths, nil, sel.Recursive)
	}

	cli.Writeln(stderr, "Watch mode active. Press Ctrl+C to stop.")

	// Run initial tests
	runTests(watchCtx, files, opts, sel, reporter, stdout, stderr)

	// Watch for changes
	for {
		select {
		case <-watchCtx.Done():
			return exitOK

		case event := <-watcher.Events:
			cli.Writef(stderr, "File changed: %q\n", filepath.Base(event.File))

			if len(sel.Paths) > 0 {
				if latest, err := tester.ExpandPathsFunc(sel.Paths, nil, sel.Recursive, nil); err == nil && len(latest) > 0 {
					files = latest
					sel.Files = latest
				}
			}

			// Determine which files to run
			var filesToRun []string
			if affectedOnly {
				filesToRun = event.AffectedTests
			} else {
				filesToRun = files
			}

			if len(filesToRun) == 0 {
				cli.Writef(stderr, "No affected tests to run.\n")
				continue
			}

			// Refresh dependencies for changed file (in case loads changed)
			if err := watcher.RefreshDependencies(event.File); err != nil {
				cli.Writef(stderr, "skytest: refreshing dependencies: %v\n", err)
			}

			runTests(watchCtx, filesToRun, opts, sel, reporter, stdout, stderr)
			if watchCtx.Err() != nil {
				return exitOK
			}

			cli.Writeln(stderr, "Watching for changes...")

		case err := <-watcher.Errors:
			cli.Writef(stderr, "skytest: watcher error: %v\n", err)
		}
	}
}

// shareRun adds what the per-file runners of one run share: a registry, so that
// snapshot names that share a file are detected across files too, and the names
// of files in reports.
func shareRun(opts tester.Options) tester.Options {
	if opts.SnapshotOwners == nil {
		opts.SnapshotOwners = tester.NewSnapshotOwners()
	}
	opts.Names = reportpath.New()
	return opts
}

// runTests runs the given test files and reports results.
func runTests(
	ctx context.Context,
	files []string,
	opts tester.Options,
	sel selectionInput,
	reporter tester.Reporter,
	stdout, stderr io.Writer,
) {
	result := &tester.RunResult{}
	start := time.Now()

	opts = shareRun(opts)

	for _, file := range files {
		if ctx.Err() != nil {
			return
		}
		src, err := os.ReadFile(file)
		if err != nil {
			cli.Writef(stderr, "skytest: %v\n", err)
			continue
		}

		// Convert to absolute path for clearer output
		absPath, _ := filepath.Abs(file)
		if absPath == "" {
			absPath = file
		}

		// Create a runner with the appropriate test names for this file
		fileOpts := opts
		fileOpts.TestNames = testNamesFor(file, sel.Selectors)
		fileRunner := tester.New(fileOpts)

		fileResult, err := fileRunner.RunFileContext(ctx, absPath, src)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			writeRunError(stderr, fmt.Errorf("%s: %w", file, err))
			continue
		}

		result.Files = append(result.Files, *fileResult)

		// Report file immediately for text and GitHub reporters
		switch reporter.(type) {
		case *tester.TextReporter, *tester.GitHubReporter:
			if err := reporter.Report(stdout, fileResult); err != nil {
				cli.Writef(stderr, "skytest: reporting %s: %v\n", file, err)
			}
		}

		// Fail-fast: stop processing more files after first failure
		if opts.FailFast && fileResult.HasFailures() {
			break
		}
	}

	if ctx.Err() != nil {
		return
	}
	result.Duration = time.Since(start)

	// Report summary
	reporter.ReportSummary(stdout, result)

	// Watch mode never exits on a bad selection, but must still say so.
	// sel.Files stays the full discovered list: with --affected-only, files is
	// only a subset and a selector covering none of it is not an error.
	reportSelection(result, sel, stderr)
}

func validParallelism(value string) bool {
	if value == "" || strings.EqualFold(value, "auto") {
		return true
	}
	n, err := strconv.Atoi(value)
	return err == nil && n > 0
}

// parseParallelism parses the -j flag value and returns the number of workers.
// Returns 1 for sequential execution (empty, "1", invalid values).
// Returns runtime.NumCPU() for "auto".
// Returns the parsed number for valid numeric values > 0.
func parseParallelism(flag string) int {
	if flag == "" || flag == "1" {
		return 1
	}
	if strings.EqualFold(flag, "auto") {
		return runtime.NumCPU()
	}
	n, err := strconv.Atoi(flag)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// runFile runs the tests of one file. The result of a file that cannot be read is a
// failed test: it must not hide the other files, and every report has to show it.
func runFile(ctx context.Context, file string, opts tester.Options, selectors []selector) (*tester.FileResult, error) {
	// Convert to absolute path for clearer output
	absPath, _ := filepath.Abs(file)
	if absPath == "" {
		absPath = file
	}

	src, err := os.ReadFile(file)
	if err != nil {
		name := opts.Names.Name(absPath)
		failure := tester.TestResult{
			Name:  "read file",
			File:  name,
			Error: &readError{file, err},
		}
		return &tester.FileResult{
			File:  name,
			Path:  absPath,
			Tests: []tester.TestResult{failure},
		}, nil
	}

	// Create a runner with the appropriate test names for this file
	opts.TestNames = testNamesFor(file, selectors)
	fileResult, err := tester.New(opts).RunFileContext(ctx, absPath, src)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		name := opts.Names.Name(absPath)
		failure := tester.TestResult{
			Name:  "load file",
			File:  name,
			Error: &loadError{file, err},
		}
		return &tester.FileResult{
			File:  name,
			Path:  absPath,
			Tests: []tester.TestResult{failure},
		}, nil
	}
	return fileResult, nil
}

// readError says that a test file could not be read.
type readError struct {
	file string
	err  error
}

func (e *readError) Error() string { return fmt.Sprintf("reading file %s: %v", e.file, e.err) }
func (e *readError) Unwrap() error { return e.err }

// loadError says that a test file failed to parse or load.
type loadError struct {
	file string
	err  error
}

func (e *loadError) Error() string { return fmt.Sprintf("%s: %v", e.file, e.err) }
func (e *loadError) Unwrap() error { return e.err }

// fileErrorOf returns the file-level read or load error of a test file, or nil.
func fileErrorOf(result tester.FileResult) error {
	for _, t := range result.Tests {
		switch t.Error.(type) {
		case *readError, *loadError:
			return t.Error
		}
	}
	return nil
}

// runSequential runs test files sequentially.
// Returns an error if a file has a syntax error.
func runSequential(
	ctx context.Context,
	files []string,
	opts tester.Options,
	selectors []selector,
	reporter tester.Reporter,
	stdout, _ io.Writer,
) (*tester.RunResult, error) {
	result := &tester.RunResult{}
	start := time.Now()

	opts = shareRun(opts)

	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		fileResult, err := runFileFn(ctx, file, opts, selectors)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result.Files = append(result.Files, *fileResult)

		// Report file immediately for text and GitHub reporters
		switch reporter.(type) {
		case *tester.TextReporter, *tester.GitHubReporter:
			if err := reporter.Report(stdout, fileResult); err != nil {
				return nil, fmt.Errorf("reporting %s: %w", file, err)
			}
		}

		// Fail-fast: stop processing more files after first failure
		if opts.FailFast && fileResult.HasFailures() {
			break
		}
	}

	result.Duration = time.Since(start)
	return result, nil
}

// fileRunResult holds the result of running a single file, used for parallel execution.
type fileRunResult struct {
	file       string
	fileResult *tester.FileResult
	err        error
	output     []byte // Buffered output for this file
}

type parallelJob struct {
	index int
	file  string
}

// runFileFn allows tests to synchronize parallel worker execution deterministically.
var runFileFn = runFile

// runParallel runs test files in parallel using a worker pool.
// Returns an error if any file has a syntax error.
func runParallel(
	ctx context.Context,
	files []string,
	workers int,
	opts tester.Options,
	selectors []selector,
	reporter tester.Reporter,
	stdout, _ io.Writer,
) (*tester.RunResult, error) {
	start := time.Now()

	opts = shareRun(opts)

	// Channel for file paths to process
	jobs := make(chan parallelJob, len(files))
	// Channel for results
	results := make(chan fileRunResult, len(files))

	// Track the earliest file index that triggered a stop (fail-fast or error).
	// Workers still execute any file whose index precedes firstStop so that
	// files before the first failure are never dropped.
	firstStop := int64(math.MaxInt64)
	shouldSkip := func(index int) bool {
		return int64(index) > atomic.LoadInt64(&firstStop)
	}
	recordStop := func(index int) {
		for {
			cur := atomic.LoadInt64(&firstStop)
			if int64(index) >= cur {
				return
			}
			if atomic.CompareAndSwapInt64(&firstStop, cur, int64(index)) {
				return
			}
		}
	}

	// Start workers
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				// Only skip files that come after an earlier failure/error.
				if shouldSkip(job.index) || ctx.Err() != nil {
					continue // Drain the channel but don't process
				}

				result := runFileForParallel(ctx, job.file, opts, selectors, reporter)
				results <- result

				// Record stop index on error or fail-fast failure
				if result.err != nil {
					recordStop(job.index)
				} else if opts.FailFast && result.fileResult != nil && result.fileResult.HasFailures() {
					recordStop(job.index)
				}
			}
		}()
	}

	// Send jobs in file order
	for i, file := range files {
		jobs <- parallelJob{index: i, file: file}
	}
	close(jobs)

	// Wait for workers and close results
	go func() {
		wg.Wait()
		close(results)
	}()

	// Collect results in a map to preserve file order
	resultMap := make(map[string]fileRunResult)
	for r := range results {
		resultMap[r.file] = r
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Build final result in original file order
	// Check for errors first
	runResult := &tester.RunResult{}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, ok := resultMap[file]
		if !ok {
			continue
		}

		// Return first error encountered (in file order)
		if r.err != nil {
			return nil, fmt.Errorf("%s: %w", file, r.err)
		}

		if r.fileResult != nil {
			runResult.Files = append(runResult.Files, *r.fileResult)

			// Output buffered content for text and GitHub reporters
			switch reporter.(type) {
			case *tester.TextReporter, *tester.GitHubReporter:
				_, _ = stdout.Write(r.output)
			}
		}

		// Stop reporting after first failure in fail-fast mode
		if opts.FailFast && r.fileResult != nil && r.fileResult.HasFailures() {
			break
		}
	}

	runResult.Duration = time.Since(start)
	return runResult, nil
}

// runFileForParallel runs a single file and captures its output.
func runFileForParallel(
	ctx context.Context,
	file string,
	opts tester.Options,
	selectors []selector,
	reporter tester.Reporter,
) fileRunResult {
	result := fileRunResult{file: file}

	fileResult, err := runFileFn(ctx, file, opts, selectors)
	if err != nil {
		result.err = err
		return result
	}

	result.fileResult = fileResult

	// Buffer the output for text and GitHub reporters
	switch reporter.(type) {
	case *tester.TextReporter, *tester.GitHubReporter:
		var buf bytes.Buffer
		if err := reporter.Report(&buf, fileResult); err != nil {
			result.err = fmt.Errorf("reporting %s: %w", file, err)
			return result
		}
		result.output = buf.Bytes()
	}

	return result
}
