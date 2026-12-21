package skyfmt

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/diffutil"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK          = 0
	exitNeedsFormat = 1 // --check mode: files need formatting; --engine=compare: engines disagree
	exitError       = 2 // error occurred
)

// engineCompare is the special -engine value that triggers compare mode:
// runs both buildtools and cst engines, reports divergence, writes neither
// output to disk. Used to validate the cst migration against the stable
// buildtools baseline without committing to either output.
const engineCompare = "compare"

// Run executes skyfmt with the given arguments.
// Returns exit code.
func Run(args []string) int {
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing.
func RunWithIO(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		writeFlag   bool
		diffFlag    bool
		checkFlag   bool
		typeFlag    string
		versionFlag bool
		engineFlag  string
		excludeFlag string
	)

	fs := flag.NewFlagSet("skyfmt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&writeFlag, "w", false, "write result to file instead of stdout (atomic: needs a writable directory)")
	fs.BoolVar(&diffFlag, "d", false, "display diff instead of formatted output")
	fs.BoolVar(&checkFlag, "check", false, "exit with non-zero status if files need formatting")
	fs.StringVar(&typeFlag, "type", "", "file type: build, bzl, workspace, module, default")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.StringVar(&engineFlag, "engine", "", "format engine: buildtools (default), cst, or compare")
	fs.StringVar(&excludeFlag, "exclude", "", "comma-separated directory names to skip during recursive discovery")

	fs.Usage = func() {
		writeln(stderr, "Usage: skyfmt [flags] [path ...]")
		writeln(stderr)
		writeln(stderr, "Formats Starlark files. With no paths, reads from stdin and writes to stdout.")
		writeln(stderr)
		writeln(stderr, "Flags:")
		fs.PrintDefaults()
		writeln(stderr)
		writeln(stderr, "File types:")
		writeln(stderr, "  build      BUILD, BUILD.bazel files")
		writeln(stderr, "  bzl        .bzl extension files")
		writeln(stderr, "  workspace  WORKSPACE files")
		writeln(stderr, "  module     MODULE.bazel files")
		writeln(stderr, "  default    Generic Starlark files")
		writeln(stderr)
		writeln(stderr, "Engines:")
		writeln(stderr, "  buildtools  Upstream bazelbuild/buildtools (default, stable)")
		writeln(stderr, "  cst         Native Roslyn-style stack (opt-in, in migration)")
		writeln(stderr, "  compare     Run both, report divergence, write neither (no -w)")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		writef(stdout, "skyfmt %s\n", version.String())
		return exitOK
	}

	// Validate flag combinations
	if writeFlag && diffFlag {
		writeln(stderr, "skyfmt: cannot use -w and -d together")
		return exitError
	}
	if writeFlag && checkFlag {
		writeln(stderr, "skyfmt: cannot use -w and --check together")
		return exitError
	}
	engine, isCompare, err := resolveEngine(engineFlag)
	if err != nil {
		writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}

	if isCompare && writeFlag {
		writeln(stderr, "skyfmt: -engine=compare cannot be combined with -w (compare writes neither output)")
		return exitError
	}
	kind, err := parseTypeFlag(typeFlag)
	if err != nil {
		writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}
	paths := fs.Args()
	excludes := strings.Split(excludeFlag, ",")
	if writeFlag && len(paths) == 0 {
		writeln(stderr, "skyfmt: -w requires a file path")
		return exitError
	}

	// Compare mode runs both engines and reports divergence regardless of
	// the other flags; it never writes formatted output to stdout (the
	// divergence report goes to stdout instead).
	if isCompare {
		if len(paths) == 0 {
			return compareStdin(stdin, stdout, stderr, kind)
		}
		return comparePaths(paths, stdout, stderr, kind, excludes...)
	}

	// No paths: read from stdin
	if len(paths) == 0 {
		return formatStdinWith(engine, stdin, stdout, stderr, kind, checkFlag, diffFlag)
	}

	// Format files
	return formatPathsWith(engine, paths, stdout, stderr, kind, writeFlag, diffFlag, checkFlag, excludes...)
}

// resolveEngine maps the -engine flag value to an Engine. Returns
// (engine, isCompare, error). isCompare is true only when the user
// explicitly asked for compare mode; the returned Engine is nil in that
// case because compare runs both engines internally.
func resolveEngine(name string) (formatter.Engine, bool, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	switch norm {
	case "":
		return formatter.Default, false, nil
	case engineCompare:
		return nil, true, nil
	}
	engines := formatter.Engines()
	if e, ok := engines[norm]; ok {
		return e, false, nil
	}
	known := []string{"buildtools", "cst", "compare"}
	return nil, false, fmt.Errorf("unknown engine %q (known: %s)", name, strings.Join(known, ", "))
}

func parseTypeFlag(t string) (filekind.Kind, error) {
	switch strings.ToLower(t) {
	case "":
		return "", nil // auto-detect
	case "build":
		return filekind.KindBUILD, nil
	case "bzl":
		return filekind.KindBzl, nil
	case "workspace":
		return filekind.KindWORKSPACE, nil
	case "module":
		return filekind.KindMODULE, nil
	case "default", "starlark":
		return filekind.KindStarlark, nil
	default:
		return "", fmt.Errorf("unknown file type %q (known: build, bzl, workspace, module, default)", t)
	}
}

func formatStdinWith(engine formatter.Engine, stdin io.Reader, stdout, stderr io.Writer, kind filekind.Kind, checkFlag, diffFlag bool) int {
	src, err := io.ReadAll(stdin)
	if err != nil {
		writef(stderr, "skyfmt: reading stdin: %v\n", err)
		return exitError
	}

	// Use default kind if not specified
	if kind == "" {
		kind = filekind.KindStarlark
	}

	formatted, err := engine.Format(src, "<stdin>", kind)
	if err != nil {
		writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}

	changed := !bytes.Equal(src, formatted)
	switch {
	case diffFlag:
		if changed {
			write(stdout, computeDiff("<stdin>", src, formatted))
		}
	case checkFlag:
		if changed {
			writeln(stderr, "<stdin>")
		}
	default:
		writeBytes(stdout, formatted)
	}
	if checkFlag && changed {
		return exitNeedsFormat
	}
	return exitOK
}

func formatPathsWith(engine formatter.Engine, paths []string, stdout, stderr io.Writer, kind filekind.Kind, writeFlag, diffFlag, checkFlag bool, excludes ...string) int {
	var files []string
	hasError := false

	// Expand paths (including directories)
	for _, path := range paths {
		expanded, err := expandPath(path, excludes...)
		if err != nil {
			writef(stderr, "skyfmt: %v\n", err)
			hasError = true
		}
		files = append(files, expanded...)
	}

	if len(files) == 0 {
		writeln(stderr, "skyfmt: no files to format")
		if hasError {
			return exitError
		}
		return exitOK
	}

	needsFormat := false

	for _, path := range files {
		result := formatter.FormatFileWith(engine, path, kind)

		if result.Err != nil {
			writef(stderr, "skyfmt: %s: %v\n", path, result.Err)
			hasError = true
			continue
		}

		changed := result.Changed()
		needsFormat = needsFormat || changed

		switch {
		case diffFlag:
			if changed {
				write(stdout, computeDiff(path, result.Original, result.Formatted))
			}
		case checkFlag:
			if changed {
				writeln(stdout, path)
			}
		case writeFlag:
			if changed {
				if err := atomicfile.Replace(path, result.Formatted, 0o644); err != nil {
					writef(stderr, "skyfmt: %s: %v\n", path, err)
					hasError = true
				}
			}
		default:
			if len(files) > 1 {
				writef(stdout, "==> %s <==\n", path)
			}
			writeBytes(stdout, result.Formatted)
			if len(files) > 1 {
				writeln(stdout)
			}
		}
	}

	if hasError {
		return exitError
	}
	if checkFlag && needsFormat {
		return exitNeedsFormat
	}
	return exitOK
}

// expandPath expands a path to a list of files to format.
// If path is a directory, it recursively finds all Starlark files.
func expandPath(path string, excludes ...string) ([]string, error) {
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
		if err != nil {
			failures = append(failures, err)
			return nil
		}
		if d.IsDir() {
			// Explicit roots are always searched.
			if p != root && filekind.SkipDirectory(d.Name(), excludes...) {
				return filepath.SkipDir
			}
			return nil
		}
		if filekind.IsStarlarkFile(d.Name()) && isRegularEntry(p, d) {
			files = append(files, p)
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

// computeDiff returns a unified diff between original and formatted content,
// or "" when they are equal. See diffutil.UnifiedFile for how the file is named.
func computeDiff(path string, original, formatted []byte) string {
	return diffutil.UnifiedFile(path, original, formatted)
}

// Helper functions for writing output.
// Write errors are intentionally ignored because:
//  1. These functions write to stdout/stderr where there's no reasonable recovery
//     if the terminal/pipe is broken (EPIPE, etc.)
//  2. If we can't write error messages, we can't report the write failure either
//  3. The exit code still reflects the actual operation status
//
// Note: File output (-w flag) goes through atomicfile.Replace, which reports errors.
func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}

func write(w io.Writer, s string) {
	_, _ = io.WriteString(w, s)
}

func writeBytes(w io.Writer, b []byte) {
	_, _ = w.Write(b)
}
