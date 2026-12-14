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

	"github.com/albertocavalcante/sky/internal/starlark/checker"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK      = 0
	exitError   = 1
	exitWarning = 2
)

// Run executes skycheck with the given arguments.
// Returns exit code.
func Run(args []string) int {
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing.
func RunWithIO(_ context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	var (
		jsonFlag              bool
		versionFlag           bool
		quietFlag             bool
		formatFlag, sarifRoot string
	)

	fs := flag.NewFlagSet("skycheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&jsonFlag, "json", false, "output diagnostics as JSON")
	fs.StringVar(&formatFlag, "format", "", "output format: text, json, sarif")
	fs.StringVar(&sarifRoot, "sarif-root", ".", "checkout root for SARIF source paths")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.BoolVar(&quietFlag, "quiet", false, "only output errors, suppress warnings")

	fs.Usage = func() {
		writeln(stderr, "Usage: skycheck [flags] <files...>")
		writeln(stderr)
		writeln(stderr, "Static analysis for Starlark files.")
		writeln(stderr)
		writeln(stderr, "Checks for:")
		writeln(stderr, "  - Undefined names")
		writeln(stderr, "  - Unused local variables")
		writeln(stderr, "  - Parse errors")
		writeln(stderr)
		writeln(stderr, "Flags:")
		fs.PrintDefaults()
		writeln(stderr)
		writeln(stderr, "Examples:")
		writeln(stderr, "  skycheck file.star              # Check a single file")
		writeln(stderr, "  skycheck *.star                 # Check multiple files")
		writeln(stderr, "  skycheck --json file.star       # Output as JSON")
		writeln(stderr, "  skycheck --format=sarif src/    # Output as SARIF 2.1.0")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		writef(stdout, "skycheck %s\n", version.String())
		return exitOK
	}
	if formatFlag != "" && formatFlag != "text" && formatFlag != "json" && formatFlag != "sarif" {
		writef(stderr, "skycheck: unknown format: %s\n", formatFlag)
		return exitError
	}
	if jsonFlag && formatFlag != "" && formatFlag != "json" {
		writeln(stderr, "skycheck: --json conflicts with --format")
		return exitError
	}
	if formatFlag == "json" {
		jsonFlag = true
	}
	sources := map[string][]byte{}
	result := checker.Result{}
	var failures []string
	failed := func(err error) int {
		if formatFlag == "sarif" {
			return outputSARIF(stdout, stderr, sarifRoot, result, sources, append(failures, err.Error()))
		}
		writef(stderr, "skycheck: %v\n", err)
		return exitError
	}

	paths := fs.Args()
	if len(paths) == 0 {
		writeln(stderr, "skycheck: no files specified")
		fs.Usage()
		return exitError
	}

	// Expand paths (handle globs and directories)
	var files []string
	for _, pattern := range paths {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return failed(fmt.Errorf("invalid pattern %q: %w", pattern, err))
		}
		if len(matches) == 0 {
			// No glob match, treat as literal path
			matches = []string{pattern}
		}
		// Expand each match (handles directories)
		for _, match := range matches {
			expanded, err := expandPath(match)
			if err != nil {
				if formatFlag == "sarif" {
					failures = append(failures, err.Error())
					continue
				}
				return failed(err)
			}
			files = append(files, expanded...)
		}
	}

	if len(files) == 0 {
		if formatFlag == "sarif" && len(failures) > 0 {
			return outputSARIF(stdout, stderr, sarifRoot, result, sources, failures)
		}
		writeln(stderr, "skycheck: no files to check")
		if formatFlag == "sarif" {
			// Same exit code as text mode, with an empty but valid report.
			return outputSARIF(stdout, stderr, sarifRoot, result, sources, nil)
		}
		return exitOK
	}

	// Create checker with default options
	opts := checker.DefaultOptions()
	c := checker.New(opts)

	// Check all files
	result.FileCount = len(files)
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			if formatFlag == "sarif" {
				failures = append(failures, err.Error())
				continue
			}
			return failed(err)
		}
		if formatFlag == "sarif" {
			sources[path] = src
		}

		diags, err := c.CheckFile(path, src)
		if err != nil {
			if formatFlag == "sarif" {
				failures = append(failures, err.Error())
				continue
			}
			return failed(err)
		}

		result.Diagnostics = append(result.Diagnostics, diags...)
	}

	// Filter if quiet mode (keep only errors)
	if quietFlag {
		result.Diagnostics = slices.DeleteFunc(result.Diagnostics, func(d checker.Diagnostic) bool {
			return d.Severity != checker.SeverityError
		})
	}

	// Output results
	if formatFlag == "sarif" {
		return outputSARIF(stdout, stderr, sarifRoot, result, sources, failures)
	}
	if jsonFlag {
		return outputJSON(stdout, result)
	}
	return outputText(stdout, result)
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
			writef(w, "%s:%d:%d: %s: %s [%s]\n",
				file, d.Pos.Line, d.Pos.Col,
				severity, d.Message, d.Code)
		}
	}

	// Summary
	if len(result.Diagnostics) > 0 {
		writeln(w)
	}
	errors := result.ErrorCount()
	warnings := result.WarningCount()
	if errors > 0 || warnings > 0 {
		writef(w, "Found %d error(s) and %d warning(s) in %d file(s)\n",
			errors, warnings, result.FileCount)
	} else {
		writef(w, "Checked %d file(s), no issues found\n", result.FileCount)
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
}

type jsonDiagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

func outputJSON(w io.Writer, result checker.Result) int {
	out := jsonOutput{
		Files:       result.FileCount,
		Errors:      result.ErrorCount(),
		Warnings:    result.WarningCount(),
		Diagnostics: make([]jsonDiagnostic, 0, len(result.Diagnostics)),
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

// expandPath expands a path to a list of files to check.
// If path is a directory, it recursively finds all Starlark files.
func expandPath(path string) ([]string, error) {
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
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Skip hidden directories
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if filekind.IsStarlarkFile(d.Name()) && isRegularEntry(p, d) {
			files = append(files, p)
		}
		return nil
	})
	return files, err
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

// Helper functions for writing output.
// Write errors are intentionally ignored because:
//  1. These functions write to stdout/stderr where there's no reasonable recovery
//     if the terminal/pipe is broken (EPIPE, etc.)
//  2. If we can't write error messages, we can't report the write failure either
//  3. The exit code still reflects the actual operation status
func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}
