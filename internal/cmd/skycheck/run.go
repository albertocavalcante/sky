package skycheck

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/cli/diagnostic"
	"github.com/albertocavalcante/sky/internal/ordered"
	"github.com/albertocavalcante/sky/internal/skyconfig/loader"
	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectnames"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"github.com/albertocavalcante/sky/internal/starlark/typeinfo"
	"github.com/albertocavalcante/sky/internal/starlark/workspacecheck"
	"github.com/albertocavalcante/sky/internal/version"
	"github.com/albertocavalcante/sky/internal/workdir"
)

// Exit codes
const (
	exitOK      = 0
	exitError   = 1
	exitWarning = 2
)

// severityCodes are the diagnostic codes whose severity can be overridden, in
// the order their configured levels are validated.
var severityCodes = []string{"unknown-name", "unused", "rejected-syntax"}

// Run executes skycheck with the given arguments.
// Returns exit code.
func Run(args []string) int {
	cli.CollectLessOften()
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing. Cancellation is checked
// during discovery and between files; a read or parse already in progress
// completes before it can be observed.
func RunWithIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	report := cli.NewReport(stdout)
	return report.Exit("skycheck", run(ctx, args, stdin, report, stderr), exitError, stderr)
}

func run(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	var (
		jsonFlag              bool
		versionFlag           bool
		quietFlag             bool
		formatFlag, sarifRoot string
		extraNames            []string
		excludeFlag           string
		extensions            []string
		dialectFlag           string
		warningErrors         bool
		severityFlags         = map[string]string{}
	)

	fs := flag.NewFlagSet("skycheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&jsonFlag, "json", false, "output diagnostics as JSON")
	fs.StringVar(&formatFlag, "format", "", "output format: text, rich, json, sarif")
	var richOptions diagnostic.Options
	richOptions.Bind(fs)
	fs.StringVar(&sarifRoot, "sarif-root", ".", "checkout root for SARIF source paths")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.BoolVar(&quietFlag, "quiet", false, "only output errors, suppress warnings")
	fs.StringVar(&excludeFlag, "exclude", "", "comma-separated directory names to skip during recursive discovery")
	fs.BoolVar(&warningErrors, "warnings-as-errors", false, "treat warnings as errors")
	fs.Func("severity", "report unknown-name, unused or rejected-syntax as error or warning (code=level; repeatable)", func(value string) error {
		code, level, ok := strings.Cut(value, "=")
		if !ok || !slices.Contains(severityCodes, code) || (level != "error" && level != "warning") {
			return fmt.Errorf("invalid severity %q (expected code=error or code=warning, with code one of %s)", value, strings.Join(severityCodes, ", "))
		}
		severityFlags[code] = level
		return nil
	})
	fs.Func("dialect", choice.FlagHelp, func(value string) error {
		dialectFlag = value
		return choice.CheckFlag(value)
	})
	fs.Func("ext", "comma-separated file extensions to check as well in directories (repeatable)", func(value string) error {
		exts, err := parseExtensions(value)
		extensions = append(extensions, exts...)
		return err
	})
	fs.Func("predeclared", "comma-separated names to treat as predeclared in every file (repeatable)", func(value string) error {
		names, err := parseNames(value)
		extraNames = append(extraNames, names...)
		return err
	})

	usage := func(w io.Writer) {
		cli.Writeln(w, "Usage: skycheck [flags] <files...>")
		cli.Writeln(w, "Finds Starlark code that will fail, without running it.")
		cli.Writeln(w)
		cli.Writeln(w, "Examples:")
		cli.Writeln(w, "  skycheck file.star              # Check a file")
		cli.Writeln(w, "  skycheck --format=rich file.star # Show source ranges")
		cli.Writeln(w, "  skycheck src/                   # Check a directory")
		cli.Writeln(w, "  skycheck --json file.star       # JSON diagnostics")
		cli.Writeln(w, "  skycheck --format=sarif src/    # SARIF diagnostics")
		cli.Writeln(w, "  skycheck --dialect=buck2 .      # Check .bzl files as Buck2")
		cli.Writeln(w)
		cli.Writeln(w, "Checks names, function arguments, unused locals, parse errors")
		cli.Writeln(w, "and syntax rejected by the file's Bazel or Buck2 dialect.")
		cli.Writeln(w, "For code that runs but could be better, use skylint.")
		cli.Writeln(w)
		cli.Writeln(w, "Flags:")
		fs.VisitAll(func(f *flag.Flag) {
			name, description := flag.UnquoteUsage(f)
			label := "  --" + f.Name
			if name != "" {
				label += " " + name
			}
			cli.Writeln(w, label)
			if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
				description += " (default: " + f.DefValue + ")"
			}
			writeWrappedHelp(w, description)
		})
	}
	// flag calls Usage itself on help and unknown flags. Keep control of the
	// stream and avoid dumping the full guide for a typo.
	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			usage(stdout)
			return exitOK
		}
		if name, ok := strings.CutPrefix(err.Error(), "flag provided but not defined: -"); ok {
			if suggestion := suggestFlag(name, fs); suggestion != "" {
				cli.Writef(stderr, "Did you mean --%s?\n", suggestion)
			}
		}
		cli.Writeln(stderr, "Run with --help for available flags.")
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skycheck %s\n", version.String())
		return exitOK
	}

	if formatFlag == "rich" {
		stderr = diagnostic.Messages{Out: stderr}
	}
	if err := richOptions.Validate(); err != nil {
		cli.Writef(stderr, "skycheck: %v\n", err)
		return exitError
	}
	unknownFormat := formatFlag != "" &&
		formatFlag != "rich" &&
		formatFlag != "text" &&
		formatFlag != "json" &&
		formatFlag != "sarif"
	if unknownFormat {
		cli.Writef(stderr, "skycheck: unknown format: %s\n", formatFlag)
		return exitError
	}
	if jsonFlag && formatFlag != "" && formatFlag != "json" {
		cli.Writeln(stderr, "skycheck: --json conflicts with --format")
		return exitError
	}
	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skycheck: %v\n", err)
		return exitError
	}
	if formatFlag == "json" {
		jsonFlag = true
	}

	cfg, cfgPath, err := loader.DiscoverConfig("")
	if err != nil {
		cli.Writef(stderr, "skycheck: config: %v\n", err)
		return exitError
	}
	dialects, err := choice.New(dialectFlag, cfg.Dialect, cfgPath, choice.NewMarkers())
	if err != nil {
		cli.Writef(stderr, "skycheck: %v\n", err)
		return exitError
	}

	globalWarningErrors := cfg.Check.WarningsAsErrors
	warningFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "warnings-as-errors" {
			warningFlagSet = true
			globalWarningErrors = warningErrors
		}
	})

	levels := map[string]string{
		"unknown-name":    cfg.Check.Severity.UnknownName,
		"unused":          cfg.Check.Severity.Unused,
		"rejected-syntax": cfg.Check.Severity.RejectedSyntax,
	}
	for _, code := range severityCodes {
		level := levels[code]
		if level != "" && level != "error" && level != "warning" {
			cli.Writef(stderr, "skycheck: invalid severity for %s: %q\n", code, level)
			return exitError
		}
	}

	sources := map[string][]byte{}
	var richView diagnostic.View
	if formatFlag == "rich" {
		richView = richOptions.View(stdout)
	}
	excerpts := map[string]diagnostic.Source{}
	result := checker.Result{}
	var failures []inputFailure
	failed := func(err error) int {
		cli.Writef(stderr, "skycheck: %v\n", err)
		return exitError
	}

	paths := fs.Args()
	if len(paths) == 0 {
		cli.Writeln(stderr, "skycheck: no files specified")
		usage(stderr)
		return exitError
	}

	if note := dialects.NameFiles(paths); note != "" {
		cli.Writef(stderr, "skycheck: %s\n", note)
	}
	if !quietFlag {
		for _, warning := range dialects.Warnings() {
			cli.Writef(stderr, "skycheck: warning: %s\n", warning)
		}
	}

	// Expand paths (handle globs and directories)
	var files []string
	excludes, err := filekind.ParseExcludes(excludeFlag)
	if err != nil {
		cli.Writef(stderr, "skycheck: %v\n", err)
		return exitError
	}
	seen := make(map[string]bool)
	var dir workdir.Dir
	for _, pattern := range paths {
		if err := ctx.Err(); err != nil {
			return failed(err)
		}
		// Prefer a literal filesystem path to glob syntax, including paths
		// containing brackets or other glob metacharacters.
		matches := []string{pattern}
		if _, err := os.Lstat(pattern); os.IsNotExist(err) {
			globbed, err := filepath.Glob(pattern)
			if err != nil {
				return failed(fmt.Errorf("invalid pattern %q: %w", pattern, err))
			}
			if len(globbed) > 0 {
				matches = globbed
			}
		}
		// Expand each match (handles directories)
		for _, match := range matches {
			if ignoredFile(dialects, match, extensions) {
				if !quietFlag {
					cli.Writef(stderr, "skycheck: warning: non-Starlark file %q was ignored\n", match)
				}
				continue
			}
			expanded, err := expandPathWithPolicy(ctx, dialects, match, extensions, formatFlag == "sarif", excludes...)
			if err := ctx.Err(); err != nil {
				return failed(err)
			}
			if err != nil {
				failures = appendInputFailures(failures, match, err)
				if formatFlag != "sarif" {
					cli.Writef(stderr, "skycheck: %v\n", err)
				}
			}
			for _, file := range expanded {
				key, err := dir.Abs(file)
				if err != nil {
					key = filepath.Clean(file)
				}
				if !seen[key] {
					seen[key] = true
					files = append(files, file)
				}
			}
		}
	}

	if len(files) == 0 {
		if formatFlag == "sarif" {
			for _, failure := range failures {
				cli.Writef(stderr, "skycheck: %s\n", failure.Message)
			}
			cli.Writeln(stderr, "skycheck: no files to check; SARIF report not written")
			return exitError
		}
		if len(failures) == 0 {
			cli.Writeln(stderr, "skycheck: no files to check")
		}

		// Empty output is not valid JSON.
		code := exitOK
		if jsonFlag {
			code = outputJSON(stdout, result, []classifier.FileDialect{}, failures)
		}
		if len(failures) > 0 {
			return exitError
		}
		return code
	}

	// Each file gets the predeclared names of its dialect and kind.
	checkFile := newFileChecker(ctx, dialects, dialectnames.Provider{Set: dialects.Defined()}, extraNames)
	wsChecker := workspacecheck.New(workspacecheck.Options{AssumeUnchanged: true})

	// Files are read and checked concurrently. This loop takes the results one
	// after another in the order of files, and it alone writes and decides.
	type fileResult struct {
		src      []byte
		readErr  error
		class    classifier.Classification
		classErr error
		diags    []checker.Diagnostic
		err      error // of the check
	}
	check := func(path string) (r fileResult) {
		if r.src, r.readErr = filekind.ReadRegularFile(path); r.readErr != nil {
			return r
		}
		r.class, r.classErr = dialects.Classify(path)
		if r.diags, r.err = checkFile(path, r.src); r.err != nil {
			return r
		}
		if r.classErr == nil && r.class.Dialect == "bazel" {
			r.diags = wsChecker.WithoutPreludeNames(path, r.diags)
			if wsDiags := wsChecker.CheckFile(path, r.src); len(wsDiags) > 0 {
				r.diags = workspacecheck.Merge(r.diags, wsDiags)
				slices.SortStableFunc(r.diags, func(a, b checker.Diagnostic) int {
					if a.Pos.Line != b.Pos.Line {
						return int(a.Pos.Line) - int(b.Pos.Line)
					}
					return int(a.Pos.Col) - int(b.Pos.Col)
				})
			}
		}
		return r
	}

	// Check all files
	var reasons []classifier.Reason
	fileDialects := make([]classifier.FileDialect, 0, len(files))
	next := 0
	for r, err := range ordered.Map(ctx, files, check) {
		if err == nil {
			err = ctx.Err() // also stops results that are ready
		}
		if err != nil {
			return failed(err)
		}
		path := files[next]
		next++
		if err := r.readErr; err != nil {
			// The findings of the other files are still worth reporting.
			err = fmt.Errorf("%s: %w", path, err)
			failures = append(failures, inputFailure{path, err.Error()})
			if formatFlag != "sarif" {
				cli.Writef(stderr, "skycheck: %v\n", err)
			}
			continue
		}
		result.FileCount++
		if formatFlag == "sarif" {
			sources[path] = r.src
		}
		if r.classErr == nil {
			reasons = append(reasons, r.class.Reason)
			if jsonFlag {
				fileDialects = append(fileDialects, classifier.NewFileDialect(path, r.class))
			}
		}

		if err := r.err; err != nil {
			if formatFlag == "sarif" {
				failures = append(failures, inputFailure{path, err.Error()})
				continue
			}
			return failed(err)
		}
		if formatFlag == "sarif" {
			for _, d := range r.diags {
				if d.Code == "parse-error" {
					failures = append(failures, inputFailure{path, fmt.Sprintf("%s: %s", path, d.Message)})
				}
			}
		}
		if formatFlag == "rich" && len(r.diags) > 0 {
			excerpts[path] = captureLines(richView, r.src, r.diags)
		}
		result.Diagnostics = append(result.Diagnostics, r.diags...)
	}

	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	// Apply severity before filtering and rendering so all formats and exit codes agree.
	for i := range result.Diagnostics {
		d := &result.Diagnostics[i]
		if d.Severity == checker.SeverityWarning && globalWarningErrors {
			d.Severity = checker.SeverityError
		}
		switch levels[d.Code] {
		case "error":
			d.Severity = checker.SeverityError
		case "warning":
			d.Severity = checker.SeverityWarning
		}
		if warningFlagSet && warningErrors && d.Severity == checker.SeverityWarning {
			d.Severity = checker.SeverityError
		}
		switch severityFlags[d.Code] {
		case "error":
			d.Severity = checker.SeverityError
		case "warning":
			d.Severity = checker.SeverityWarning
		}
	}

	// Filter if quiet mode (keep only errors)
	if quietFlag {
		result.Diagnostics = slices.DeleteFunc(result.Diagnostics, func(d checker.Diagnostic) bool {
			return d.Severity != checker.SeverityError
		})
	}

	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	// Output results
	if formatFlag == "sarif" {
		if len(failures) > 0 {
			for _, failure := range failures {
				cli.Writef(stderr, "skycheck: %s\n", failure.Message)
			}
			cli.Writeln(stderr, "skycheck: incomplete scan; SARIF report not written")
			return exitError
		}
		return outputSARIF(stdout, stderr, sarifRoot, result, sources, nil, reasons)
	}
	var code int
	if jsonFlag {
		code = outputJSON(stdout, result, fileDialects, failures)
	} else if formatFlag == "rich" && result.FileCount > 0 {
		if err := outputRich(stdout, richView, result, excerpts, len(failures)); err != nil {
			return failed(err)
		}
		code = checkExit(result.ErrorCount(), result.WarningCount())
	} else if result.FileCount > 0 {
		// Without a checked file, "no issues found" would hide the read errors.
		code = outputText(stdout, result, len(failures))
	}
	if len(failures) > 0 {
		return exitError
	}
	return code
}

type inputFailure struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// A directory walk can return several independent failures for one root.
func appendInputFailures(dst []inputFailure, root string, err error) []inputFailure {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			dst = appendInputFailures(dst, root, child)
		}
		return dst
	}
	if e, ok := err.(*os.PathError); ok {
		root = e.Path
	}
	return append(dst, inputFailure{root, err.Error()})
}

func outputText(w io.Writer, result checker.Result, failures int) int {
	// Group by file
	byFile := make(map[string][]checker.Diagnostic)
	for _, d := range result.Diagnostics {
		byFile[d.Pos.Filename()] = append(byFile[d.Pos.Filename()], d)
	}

	for _, file := range slices.Sorted(maps.Keys(byFile)) {
		for _, d := range byFile[file] {
			severity := strings.ToLower(d.Severity.String())
			cli.Writef(w, "%s:%d:%d: %s: %s [%s]\n",
				file, d.Pos.Line, d.Pos.Col,
				severity, d.Message, d.Code)
		}
	}

	// Summary
	if len(result.Diagnostics) > 0 {
		cli.Writeln(w)
	}
	errors := result.ErrorCount()
	warnings := result.WarningCount()
	if errors > 0 || warnings > 0 {
		cli.Writef(w, "Found %d error(s) and %d warning(s) in %d file(s)\n",
			errors, warnings, result.FileCount)
	} else if failures == 0 {
		cli.Writef(w, "Checked %d file(s), no issues found\n", result.FileCount)
	}

	if failures > 0 {
		files, inputs := "files", "input failures"
		if result.FileCount == 1 {
			files = "file"
		}
		if failures == 1 {
			inputs = "input failure"
		}
		cli.Writef(w, "Incomplete check: %d %s checked, %d %s\n", result.FileCount, files, failures, inputs)
	}

	return checkExit(errors, warnings)
}

func checkExit(errors, warnings int) int {
	if errors > 0 {
		return exitError
	}
	if warnings > 0 {
		return exitWarning
	}
	return exitOK
}

type jsonOutput struct {
	Incomplete  bool             `json:"incomplete,omitempty"`
	InputErrors []inputFailure   `json:"input_errors,omitempty"`
	Files       int              `json:"files"`
	Errors      int              `json:"errors"`
	Warnings    int              `json:"warnings"`
	Diagnostics []jsonDiagnostic `json:"diagnostics"`
	// Dialects has an entry for every file, also without a diagnostic.
	Dialects []classifier.FileDialect `json:"dialects"`
}

type jsonDiagnostic struct {
	File        string           `json:"file"`
	Line        int              `json:"line"`
	Column      int              `json:"column"`
	Severity    string           `json:"severity"`
	Code        string           `json:"code"`
	Message     string           `json:"message"`
	EndLine     int              `json:"end_line,omitempty"`
	EndColumn   int              `json:"end_column,omitempty"`
	Related     []jsonRelated    `json:"related,omitempty"`
	Suggestions []jsonSuggestion `json:"suggestions,omitempty"`
}

type jsonRelated struct {
	File      string `json:"file"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	EndLine   int    `json:"end_line"`
	EndColumn int    `json:"end_column"`
	Label     string `json:"label"`
}

type jsonSuggestion struct {
	Expected      string `json:"expected"`
	Replacement   string `json:"replacement"`
	Applicability string `json:"applicability"`
}

func outputJSON(w io.Writer, result checker.Result, dialects []classifier.FileDialect, failures []inputFailure) int {
	out := jsonOutput{
		Incomplete:  len(failures) > 0,
		InputErrors: failures,
		Files:       result.FileCount,
		Errors:      result.ErrorCount(),
		Warnings:    result.WarningCount(),
		Diagnostics: make([]jsonDiagnostic, 0, len(result.Diagnostics)),
		Dialects:    dialects,
	}

	for _, d := range result.Diagnostics {
		item := jsonDiagnostic{
			File:     d.Pos.Filename(),
			Line:     int(d.Pos.Line),
			Column:   int(d.Pos.Col),
			Severity: strings.ToLower(d.Severity.String()),
			Code:     d.Code,
			Message:  d.Message,
		}
		if checker.ValidRange(d.Pos, d.End) {
			item.EndLine, item.EndColumn = int(d.End.Line), int(d.End.Col)
			hasReviewSuggestion := d.Suggestion != nil &&
				d.Suggestion.Expected != "" &&
				d.Suggestion.Replacement != "" &&
				d.Suggestion.Applicability == "review"
			if hasReviewSuggestion {
				item.Suggestions = []jsonSuggestion{{
					Expected:      d.Suggestion.Expected,
					Replacement:   d.Suggestion.Replacement,
					Applicability: d.Suggestion.Applicability,
				}}
			}
		}
		if r := d.Related; r != nil && checker.ValidRange(r.Pos, r.End) {
			item.Related = []jsonRelated{{
				File:      r.Pos.Filename(),
				Line:      int(r.Pos.Line),
				Column:    int(r.Pos.Col),
				EndLine:   int(r.End.Line),
				EndColumn: int(r.End.Col),
				Label:     r.Label,
			}}
		}
		out.Diagnostics = append(out.Diagnostics, item)
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return exitError
	}

	return checkExit(out.Errors, out.Warnings)
}

// newFileChecker returns a function that checks a file with the environment
// the provider reports for the file's dialect and kind, plus the names skytest
// binds if it is a test file, the names sky binds if it is one of its config
// files, any shebang-identified host environment, and the extra names. Files
// with the same environment share a checker. The function is safe to call
// concurrently if cl and p are.
func newFileChecker(ctx context.Context, cl classifier.Classifier, p builtins.EnvironmentProvider, extra []string) func(path string, src []byte) ([]checker.Diagnostic, error) {
	type key struct {
		dialect string
		kind    filekind.Kind
		test    bool
		config  bool
		shebang string
		guessed bool
	}
	type host struct {
		checker *checker.Checker
		env     builtins.Environment // for types
	}
	var mu sync.Mutex // guards cache
	cache := make(map[key]host)
	return func(path string, src []byte) ([]checker.Diagnostic, error) {
		class, err := cl.Classify(path)
		if err != nil {
			return nil, fmt.Errorf("classifying %s: %w", path, err)
		}
		testEnv, isTest := predeclared.Skytest(path)
		configEnv, isConfig := predeclared.SkyConfig(path)
		shebangEnv, shebangHost, _ := predeclared.ShebangFor(path, class, src)
		k := key{class.Dialect, class.FileKind, isTest, isConfig, shebangHost, class.Unsure}
		mu.Lock()
		h, ok := cache[k]
		if !ok {
			opts := checker.OptionsFor(p, k.dialect, k.kind).
				WithEnvironment(testEnv).
				WithEnvironment(configEnv).
				WithEnvironment(shebangEnv)
			if class.Unsure {
				opts = opts.ForGuessedHost()
			}
			h.checker = checker.New(opts.WithEnvironment(builtins.Environment{Names: extra}))
			h.env, _ = p.Environment(k.dialect, k.kind)
			h.env.Names = slices.Concat(h.env.Names, testEnv.Names, configEnv.Names, shebangEnv.Names, extra)
			cache[k] = h
		}
		mu.Unlock()
		diags, err := h.checker.CheckFile(path, src)
		for i := range diags {
			if strings.HasPrefix(diags[i].Message, annotation.NotAllowed) {
				diags[i].Message += predeclared.TypesHint(p, path)
			}
		}
		if err != nil {
			return diags, err
		}
		return typeinfo.Parse(src, h.env).AddCheck(ctx, path, src, diags)
	}
}

// parseNames splits a comma-separated list of Starlark identifiers.
// Spaces around a name are ignored.
func parseNames(value string) ([]string, error) {
	names := strings.Split(value, ",")
	for i, name := range names {
		name = strings.TrimSpace(name)
		if !isIdentifier(name) {
			return nil, fmt.Errorf("%q is not a Starlark identifier", name)
		}
		names[i] = name
	}
	return names, nil
}

// isIdentifier reports whether name is a Starlark identifier: a letter or
// underscore, then letters, digits or underscores, and not a keyword.
func isIdentifier(name string) bool {
	if name == "" || source.IsReservedWord(name) {
		return false
	}
	for i, r := range name {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

func expandPathWithPolicy(ctx context.Context, cl classifier.Classifier, path string, extensions []string, strict bool, excludes ...string) ([]string, error) {
	isSource := func(p string) bool {
		return classifier.IsSource(cl, p) || hasExtension(p, extensions) && !filekind.IsTemplateFile(p)
	}
	return filekind.ExpandPath(ctx, path, isSource, strict, excludes...)
}

// otherExtensions are those of files that are surely not Starlark. A file that
// is named on the command line and has another extension, or none, is checked.
var otherExtensions = []string{
	".c", ".cc", ".cpp", ".css", ".csv", ".go", ".h", ".html", ".java", ".js",
	".json", ".kt", ".md", ".proto", ".rs", ".rst", ".sh", ".toml", ".ts",
	".txt", ".xml", ".yaml", ".yml",
}

// ignoredFile reports whether path is a file that is not to be checked although
// it was named. Its name, as in BUILD.yaml, a dialect, --dialect or --ext can
// say that it is Starlark after all.
func ignoredFile(cl classifier.Classifier, path string, extensions []string) bool {
	if !slices.Contains(otherExtensions, strings.ToLower(filepath.Ext(path))) ||
		hasExtension(path, extensions) || classifier.IsSource(cl, path) {
		return false
	}
	class, err := cl.Classify(path)
	keepFile := err != nil ||
		class.FileKind != filekind.KindUnknown && class.FileKind != filekind.KindStarlark ||
		class.Reason.By == "flag" ||
		class.Reason.By == "rule"
	if keepFile {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func hasExtension(path string, extensions []string) bool {
	return slices.ContainsFunc(extensions, func(ext string) bool { return strings.HasSuffix(path, ext) })
}

// parseExtensions splits a comma-separated list of file extensions, with or
// without their dots.
func parseExtensions(value string) ([]string, error) {
	exts := strings.Split(value, ",")
	for i, ext := range exts {
		name := strings.TrimPrefix(strings.TrimSpace(ext), ".")
		if name == "" || strings.ContainsAny(name, `./\`) {
			return nil, fmt.Errorf("invalid extension %q", ext)
		}
		exts[i] = "." + name
	}
	return exts, nil
}

// writeWrappedHelp keeps descriptions readable in an 80-column terminal.
func writeWrappedHelp(w io.Writer, description string) {
	line := "      "
	for _, word := range strings.Fields(description) {
		if len(line)+len(word)+1 > 80 && len(line) > 6 {
			cli.Writeln(w, line)
			line = "      "
		}
		if len(line) > 6 {
			line += " "
		}
		line += word
	}
	if len(line) > 6 {
		cli.Writeln(w, line)
	}
}

// suggestFlag offers only a unique single-edit match, including a swap.
func suggestFlag(name string, fs *flag.FlagSet) string {
	match := ""
	ambiguous := false
	fs.VisitAll(func(f *flag.Flag) {
		if oneFlagEdit(name, f.Name) {
			if match != "" {
				ambiguous = true
			}
			match = f.Name
		}
	})
	if ambiguous {
		return ""
	}
	return match
}

func oneFlagEdit(a, b string) bool {
	if a == b {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	for i := 0; i < len(a); i++ {
		if a[i] == b[i] {
			continue
		}
		if len(a) < len(b) {
			return a[i:] == b[i+1:]
		}
		if a[i+1:] == b[i+1:] {
			return true
		}
		return i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:]
	}
	return len(b) == len(a)+1
}
