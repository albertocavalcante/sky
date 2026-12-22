package skycheck

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/skyconfig/loader"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectnames"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/version"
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
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing. Cancellation is checked
// during discovery and between files; a read or parse already in progress
// completes before it can be observed.
func RunWithIO(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	var (
		jsonFlag              bool
		versionFlag           bool
		quietFlag             bool
		formatFlag, sarifRoot string
		extraNames            []string
		excludeFlag           string
		dialectFlag           string
		warningErrors         bool
		severityFlags         = map[string]string{}
	)

	fs := flag.NewFlagSet("skycheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&jsonFlag, "json", false, "output diagnostics as JSON")
	fs.StringVar(&formatFlag, "format", "", "output format: text, json, sarif")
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
	fs.Func("predeclared", "comma-separated names to treat as predeclared in every file (repeatable)", func(value string) error {
		names, err := parseNames(value)
		extraNames = append(extraNames, names...)
		return err
	})

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skycheck [flags] <files...>")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Static analysis for Starlark files.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Checks for:")
		cli.Writeln(stderr, "  - Undefined names (each file kind gets its dialect's builtins,")
		cli.Writeln(stderr, "    e.g. Bazel rules in BUILD files and module() in MODULE.bazel,")
		cli.Writeln(stderr, "    skytest files get assert, json and struct,")
		cli.Writeln(stderr, "    and config.sky and sky.star get getenv, struct and the like)")
		cli.Writeln(stderr, "  - Unused local variables")
		cli.Writeln(stderr, "  - Parse errors")
		cli.Writeln(stderr, "  - Syntax that Bazel rejects in the file's kind, such as def in BUILD")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Examples:")
		cli.Writeln(stderr, "  skycheck file.star              # Check a single file")
		cli.Writeln(stderr, "  skycheck *.star                 # Check multiple files")
		cli.Writeln(stderr, "  skycheck --json file.star       # Output as JSON")
		cli.Writeln(stderr, "  skycheck --format=sarif src/    # Output as SARIF 2.1.0")
		cli.Writeln(stderr, "  skycheck --predeclared=x,y .    # Also accept the names x and y")
		cli.Writeln(stderr, "  skycheck --dialect=buck2 .      # Check .bzl files as Buck2's")
		cli.Writeln(stderr, "  skycheck --dialect=my.pyi .     # Check files of the host that my.pyi describes")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skycheck %s\n", version.String())
		return exitOK
	}
	if formatFlag != "" && formatFlag != "text" && formatFlag != "json" && formatFlag != "sarif" {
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
	levels := map[string]string{"unknown-name": cfg.Check.Severity.UnknownName, "unused": cfg.Check.Severity.Unused, "rejected-syntax": cfg.Check.Severity.RejectedSyntax}
	for _, code := range severityCodes {
		level := levels[code]
		if level != "" && level != "error" && level != "warning" {
			cli.Writef(stderr, "skycheck: invalid severity for %s: %q\n", code, level)
			return exitError
		}
	}
	sources := map[string][]byte{}
	result := checker.Result{}
	var failures []string
	failed := func(err error) int {
		cli.Writef(stderr, "skycheck: %v\n", err)
		return exitError
	}

	paths := fs.Args()
	if len(paths) == 0 {
		cli.Writeln(stderr, "skycheck: no files specified")
		fs.Usage()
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
	excludes := strings.Split(excludeFlag, ",")
	seen := make(map[string]bool)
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
			expanded, err := expandPathWithPolicy(ctx, dialects, match, formatFlag == "sarif", excludes...)
			if err := ctx.Err(); err != nil {
				return failed(err)
			}
			if err != nil {
				failures = append(failures, err.Error())
				if formatFlag != "sarif" {
					cli.Writef(stderr, "skycheck: %v\n", err)
				}
			}
			for _, file := range expanded {
				key, err := filepath.Abs(file)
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
				cli.Writef(stderr, "skycheck: %s\n", failure)
			}
			cli.Writeln(stderr, "skycheck: no files to check; SARIF report not written")
			return exitError
		}
		if len(failures) > 0 {
			return exitError
		}
		cli.Writeln(stderr, "skycheck: no files to check")
		return exitOK
	}

	// Each file gets the predeclared names of its dialect and kind.
	checkFile := newFileChecker(dialects, dialectnames.Provider{Set: dialects.Defined()}, extraNames)

	// Check all files
	result.FileCount = len(files)
	fileDialects := make([]classifier.FileDialect, 0, len(files))
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return failed(err)
		}
		src, err := filekind.ReadRegularFile(path)
		if err != nil {
			err = fmt.Errorf("%s: %w", path, err)
			if formatFlag == "sarif" {
				failures = append(failures, err.Error())
				continue
			}
			return failed(err)
		}
		if formatFlag == "sarif" {
			sources[path] = src
		}
		if class, err := dialects.Classify(path); err == nil && jsonFlag {
			fileDialects = append(fileDialects, classifier.FileDialect{Path: path, Dialect: class.Dialect, Reason: class.Reason})
		}

		diags, err := checkFile(path, src)
		if err != nil {
			if formatFlag == "sarif" {
				failures = append(failures, err.Error())
				continue
			}
			return failed(err)
		}
		if formatFlag == "sarif" {
			for _, d := range diags {
				if d.Code == "parse-error" {
					failures = append(failures, fmt.Sprintf("%s: %s", path, d.Message))
				}
			}
		}
		result.Diagnostics = append(result.Diagnostics, diags...)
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
				cli.Writef(stderr, "skycheck: %s\n", failure)
			}
			cli.Writeln(stderr, "skycheck: incomplete scan; SARIF report not written")
			return exitError
		}
		return outputSARIF(stdout, stderr, sarifRoot, result, sources, nil)
	}
	var code int
	if jsonFlag {
		code = outputJSON(stdout, result, fileDialects)
	} else {
		code = outputText(stdout, result)
	}
	if len(failures) > 0 {
		return exitError
	}
	return code
}

func outputText(w io.Writer, result checker.Result) int {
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
	} else {
		cli.Writef(w, "Checked %d file(s), no issues found\n", result.FileCount)
	}

	// Return code
	if errors > 0 {
		return exitError
	}
	if warnings > 0 {
		return exitWarning
	}
	return exitOK
}

type jsonOutput struct {
	Files       int              `json:"files"`
	Errors      int              `json:"errors"`
	Warnings    int              `json:"warnings"`
	Diagnostics []jsonDiagnostic `json:"diagnostics"`
	// Dialects has an entry for every file, also without a diagnostic.
	Dialects []classifier.FileDialect `json:"dialects"`
}

type jsonDiagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

func outputJSON(w io.Writer, result checker.Result, dialects []classifier.FileDialect) int {
	out := jsonOutput{
		Files:       result.FileCount,
		Errors:      result.ErrorCount(),
		Warnings:    result.WarningCount(),
		Diagnostics: make([]jsonDiagnostic, 0, len(result.Diagnostics)),
		Dialects:    dialects,
	}

	for _, d := range result.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, jsonDiagnostic{
			File:     d.Pos.Filename(),
			Line:     int(d.Pos.Line),
			Column:   int(d.Pos.Col),
			Severity: strings.ToLower(d.Severity.String()),
			Code:     d.Code,
			Message:  d.Message,
		})
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return exitError
	}

	if out.Errors > 0 {
		return exitError
	}
	if out.Warnings > 0 {
		return exitWarning
	}
	return exitOK
}

// newFileChecker returns a function that checks a file with the environment
// the provider reports for the file's dialect and kind, plus the names skytest
// binds if it is a test file, the names sky binds if it is one of its config
// files, and the extra names. Files with the same environment share a checker.
func newFileChecker(cl classifier.Classifier, p builtins.EnvironmentProvider, extra []string) func(path string, src []byte) ([]checker.Diagnostic, error) {
	type key struct {
		dialect string
		kind    filekind.Kind
		test    bool
		config  bool
	}
	cache := make(map[key]*checker.Checker)
	return func(path string, src []byte) ([]checker.Diagnostic, error) {
		class, err := cl.Classify(path)
		if err != nil {
			return nil, fmt.Errorf("classifying %s: %w", path, err)
		}
		testEnv, isTest := predeclared.Skytest(path)
		configEnv, isConfig := predeclared.SkyConfig(path)
		k := key{class.Dialect, class.FileKind, isTest, isConfig}
		c, ok := cache[k]
		if !ok {
			opts := checker.OptionsFor(p, k.dialect, k.kind).WithEnvironment(testEnv).WithEnvironment(configEnv)
			c = checker.New(opts.WithEnvironment(builtins.Environment{Names: extra}))
			cache[k] = c
		}
		diags, err := c.CheckFile(path, src)
		for i := range diags {
			if strings.HasPrefix(diags[i].Message, checker.AnnotationsNotAllowed) {
				diags[i].Message += annotationHint(p, path)
			}
		}
		return diags, err
	}
}

// annotationHint names the dialects that a user can choose for the file and that
// accept type annotations, or returns "".
func annotationHint(p builtins.EnvironmentProvider, path string) string {
	var names []string
	for _, name := range choice.Names() {
		cl, err := choice.New(name, skyconfig.DialectConfig{}, "", nil)
		if err != nil {
			continue
		}
		class, err := cl.Classify(path)
		if err != nil {
			continue
		}
		if env, ok := p.Environment(class.Dialect, class.FileKind); ok && env.Types != builtins.NoTypes {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " (" + strings.Join(names, " and ") + " allow them: use --dialect or the [dialect] config)"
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
	if name == "" || slices.Contains(starlarkKeywords, name) {
		return false
	}
	for i, r := range name {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

// starlarkKeywords are the keywords and reserved words of go.starlark.net,
// which parses the files. It leaves out assert, which the specification
// reserves, because test frameworks such as skytest bind it.
var starlarkKeywords = []string{
	"and", "as", "async", "await", "break", "class", "continue",
	"def", "del", "elif", "else", "except", "finally", "for", "from", "global",
	"if", "import", "in", "is", "lambda", "load", "nonlocal", "not", "or",
	"pass", "raise", "return", "try", "while", "with", "yield",
}

// expandPath expands a path to a list of files to check.
// If path is a directory, it recursively finds all Starlark files.
func expandPath(path string, excludes ...string) ([]string, error) {
	return expandPathWithPolicy(context.Background(), classifier.NewDefaultClassifier(), path, false, excludes...)
}

func expandPathWithPolicy(ctx context.Context, cl classifier.Classifier, path string, strict bool, excludes ...string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		// An explicit non-regular file (FIFO, device, socket) could block
		// forever when read.
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: not a regular file", path)
		}
		return []string{path}, nil
	}

	// WalkDir does not follow a symlink given as the root, so a symlink to a
	// directory would yield nothing. A trailing separator makes it resolve.
	root := path
	if li, lerr := os.Lstat(path); lerr == nil && li.Mode()&os.ModeSymlink != 0 {
		root = path + string(os.PathSeparator)
	}

	var files []string
	var failures []error
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			failures = append(failures, err)
			return nil
		}
		if d.IsDir() {
			// Skip hidden directories
			if p != root && filekind.SkipDirectory(d.Name(), excludes...) {
				return filepath.SkipDir
			}
			return nil
		}
		if classifier.IsSource(cl, p) {
			if isRegularEntry(p, d) {
				files = append(files, p)
			} else if strict {
				failures = append(failures, fmt.Errorf("%s: not a regular file", p))
			}
		}
		return nil
	})
	return files, errors.Join(append(failures, err)...)
}

// isRegularEntry reports whether a walked entry is a regular file, following
// symlinks. FIFOs, devices and sockets named like a source file are skipped
// because reading them can block forever. A dangling link is skipped; other
// stat errors keep the entry so reading it reports the error.
func isRegularEntry(path string, d os.DirEntry) bool {
	if d.Type()&os.ModeSymlink == 0 {
		return d.Type().IsRegular()
	}
	st, err := os.Stat(path)
	if err != nil {
		return !os.IsNotExist(err)
	}
	return st.Mode().IsRegular()
}
