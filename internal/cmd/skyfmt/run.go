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
	"runtime"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/diffutil"
	"github.com/albertocavalcante/sky/internal/ordered"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatstyle"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK          = 0
	exitNeedsFormat = 1 // --check mode: files need formatting; compare modes: the results differ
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
	cli.CollectLessOften()
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing.
func RunWithIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	report := cli.NewReport(stdout)
	return report.Exit("skyfmt", run(ctx, args, stdin, report, stderr), exitError, stderr)
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var (
		writeFlag   bool
		diffFlag    bool
		checkFlag   bool
		typeFlag    string
		versionFlag bool
		engineFlag  string
		excludeFlag string
		dialectFlag string
		styleFlag   string
		compareFlag string
	)

	fs := flag.NewFlagSet("skyfmt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&writeFlag, "w", false, "write result to file instead of stdout (atomic: needs a writable directory)")
	fs.BoolVar(&diffFlag, "d", false, "display diff instead of formatted output")
	fs.BoolVar(&checkFlag, "check", false, "exit with non-zero status if files need formatting")
	fs.StringVar(&typeFlag, "type", "", "file type: build, bzl, workspace, module, default")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")
	fs.StringVar(&engineFlag, "engine", "", "format engine: buildtools (default), cst, or compare")
	fs.StringVar(&styleFlag, "style", "", "write this style instead of the default: "+styleNames())
	fs.StringVar(&compareFlag, "compare", "", "show how two styles differ, as in default,lucicfg, and write no file")
	fs.StringVar(&excludeFlag, "exclude", "", "comma-separated directory names to skip during recursive discovery")
	fs.Func("dialect", choice.FlagHelp, func(value string) error {
		dialectFlag = value
		return choice.CheckFlag(value)
	})

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skyfmt [flags] [path ...]")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Formats Starlark files. With no paths, reads from stdin and writes to stdout.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "File types:")
		cli.Writeln(stderr, "  build      BUILD, BUILD.bazel files")
		cli.Writeln(stderr, "  bzl        .bzl extension files")
		cli.Writeln(stderr, "  workspace  WORKSPACE files")
		cli.Writeln(stderr, "  module     MODULE.bazel files")
		cli.Writeln(stderr, "  default    Generic Starlark files")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "With --type and --dialect, the type says what the file is for, and the dialect whose")
		cli.Writeln(stderr, "file it is: --type=build --dialect=buck2 formats like a BUCK file.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Engines:")
		cli.Writeln(stderr, "  buildtools  Upstream bazel-contrib/buildtools (default, stable); the default\n              uses cst for plain Starlark that buildtools cannot read")
		cli.Writeln(stderr, "  cst         Native Roslyn-style stack (opt-in, in migration)")
		cli.Writeln(stderr, "  compare     Run both, report divergence, write neither (no -w)")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skyfmt %s\n", version.String())
		return exitOK
	}

	if canceled(ctx, stderr) {
		return exitError
	}

	// Validate flag combinations
	if writeFlag && diffFlag {
		cli.Writeln(stderr, "skyfmt: cannot use -w and -d together")
		return exitError
	}
	if writeFlag && checkFlag {
		cli.Writeln(stderr, "skyfmt: cannot use -w and --check together")
		return exitError
	}
	engine, isCompare, err := resolveEngine(engineFlag)
	if err != nil {
		cli.Writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}

	if isCompare && writeFlag {
		cli.Writeln(stderr, "skyfmt: -engine=compare cannot be combined with -w (compare writes neither output)")
		return exitError
	}
	style, err := findStyle(styleFlag)
	if err != nil {
		cli.Writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}
	var compared comparison
	if isCompare {
		compared = compareEngines()
	}
	if compareFlag != "" {
		if writeFlag || styleFlag != "" || isCompare {
			cli.Writeln(stderr, "skyfmt: --compare cannot be combined with -w, --style or -engine=compare")
			return exitError
		}
		a, b, err := findStyles(compareFlag)
		if err != nil {
			cli.Writef(stderr, "skyfmt: %v\n", err)
			return exitError
		}
		compared, isCompare = compareStyles(engine, a, b), true
	}
	kind, err := parseTypeFlag(typeFlag)
	if err != nil {
		cli.Writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}
	paths := fs.Args()
	excludes, err := filekind.ParseExcludes(excludeFlag)
	if err != nil {
		cli.Writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}
	if writeFlag && len(paths) == 0 {
		cli.Writeln(stderr, "skyfmt: -w requires a file path")
		return exitError
	}

	ruleOf, isSource, err := fileRules(kind, dialectFlag, paths, writeFlag, stderr)
	if err != nil {
		cli.Writef(stderr, "skyfmt: %v\n", err)
		return exitError
	}

	dialectRule := ruleOf
	ruleOf = func(path string) rule { return style.apply(dialectRule(path)) }

	// Compare mode formats in both ways and reports divergence regardless of
	// the other flags; it never writes formatted output to stdout (the
	// divergence report goes to stdout instead).
	if isCompare {
		if len(paths) == 0 {
			return compared.compareStdin(ctx, stdin, stdout, stderr, ruleOf(stdinName))
		}
		return compared.comparePaths(ctx, paths, stdout, stderr, ruleOf, isSource, excludes...)
	}

	// No paths: read from stdin
	if len(paths) == 0 {
		return formatStdinWith(ctx, engine, stdin, stdout, stderr, ruleOf(stdinName), checkFlag, diffFlag)
	}

	// Format files
	return formatPathsWith(ctx, engine, paths, stdout, stderr, ruleOf, isSource, writeFlag, diffFlag, checkFlag, excludes...)
}

// stdinName stands for the standard input, which has no name to go by.
const stdinName = "<stdin>"

// rule says how a file is formatted.
type rule struct {
	kind  filekind.Kind
	while bool // the dialect allows while: see formatter.AllowWhile
	style formatstyle.Style
}

// engine returns e with the extensions that the rule allows.
func (r rule) engine(e formatter.Engine) formatter.Engine {
	if r.while {
		e = formatter.AllowWhile(e)
	}
	return formatter.InStyle(e, r.style)
}

// fileRules returns the function that decides how each file is formatted, and the one
// that says which files a walk of a directory reads. An explicit type wins over the
// name, and then the project's dialects are only read to understand the flag.
// With write, a dialect file that cannot be read is an error and not a note.
func fileRules(kind filekind.Kind, dialect string, paths []string, write bool, stderr io.Writer) (ruleOf func(path string) rule, isSource func(path string) bool, err error) {
	var project choice.Project
	if kind == "" && dialect == "" && len(paths) > 0 || dialect != "" && choice.NeedsTable(dialect) {
		var err error
		if project, err = choice.FindProject(""); err == nil {
			err = project.Unread
		}
		if err != nil {
			return nil, nil, fmt.Errorf("failed to load config: %w (--dialect=starlark or --type formats without it)", err)
		}
		if project.Ignored != "" {
			cli.Writef(stderr, "skyfmt: note: %s is not run, so its dialects are not used (use --dialect, or replace it by a sky.toml)\n", project.Ignored)
		}
	}
	dialects, note, err := choice.NewForKinds(dialect, project.Table, project.Path, choice.NewMarkers())
	if err != nil {
		return nil, nil, err
	}
	if write && dialects.Unread() {
		hint := "--dialect=starlark or --type formats without it"
		if dialect != "" {
			hint = "only a --dialect that is part of Sky formats without it"
		}
		return nil, nil, fmt.Errorf("nothing written, because a dialect file can decide how to format: %s (%s)", note, hint)
	}
	if note != "" {
		cli.Writef(stderr, "skyfmt: note: formatting without what a dialect file says: %s\n", note)
	}
	ofDialect := func(kind filekind.Kind, dialect string) rule {
		return rule{kind, dialects.AllowsWhile(dialect), dialects.Style(dialect)}
	}
	if kind != "" {
		fixed := ofDialect(choice.TypeKind(dialect, kind), dialects.FlagDialect())
		return func(string) rule { return fixed }, dialects.IsSource, nil
	}
	if note := dialects.NameFiles(paths); note != "" {
		cli.Writef(stderr, "skyfmt: %s\n", note)
	}
	return func(path string) rule {
		if path == stdinName && (dialect == "" || choice.NeedsTable(dialect)) {
			return ofDialect(filekind.KindStarlark, dialects.FlagDialect())
		}
		class, err := dialects.Classify(path)
		if err != nil {
			return rule{kind: filekind.KindUnknown}
		}
		return ofDialect(choice.FormatKind(class), class.Dialect)
	}, dialects.IsSource, nil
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

func formatStdinWith(ctx context.Context, engine formatter.Engine, stdin io.Reader, stdout, stderr io.Writer, r rule, checkFlag, diffFlag bool) int {
	src, err := io.ReadAll(stdin)
	if err != nil {
		cli.Writef(stderr, "skyfmt: reading stdin: %v\n", err)
		return exitError
	}

	if canceled(ctx, stderr) {
		return exitError
	}

	result := formatter.FormatSource(r.engine(engine), src, stdinName, r.kind)
	if result.Err != nil {
		cli.Writef(stderr, "skyfmt: %v\n", result.Err)
		return exitError
	}

	if canceled(ctx, stderr) {
		return exitError
	}
	writeNote(stderr, result)
	formatted, changed := result.Formatted, result.Changed()
	switch {
	case diffFlag:
		if changed {
			cli.Write(stdout, computeDiff(stdinName, src, formatted))
		}
	case checkFlag:
		if changed {
			cli.Writeln(stderr, stdinName)
		}
	default:
		cli.WriteBytes(stdout, formatted)
	}
	if checkFlag && changed {
		return exitNeedsFormat
	}
	return exitOK
}

func formatPathsWith(ctx context.Context, engine formatter.Engine, paths []string, stdout, stderr io.Writer, ruleOf func(string) rule, isSource func(string) bool, writeFlag, diffFlag, checkFlag bool, excludes ...string) int {
	var files []string
	hasError := false

	// Expand paths (including directories)
	for _, path := range paths {
		if canceled(ctx, stderr) {
			return exitError
		}
		expanded, err := expandPathContext(ctx, path, isSource, excludes...)
		if canceled(ctx, stderr) {
			return exitError
		}
		if err != nil {
			cli.Writef(stderr, "skyfmt: %v\n", err)
			hasError = true
		}
		files = append(files, expanded...)
	}

	files = uniquePaths(files)
	if len(files) == 0 {
		cli.Writeln(stderr, "skyfmt: no files to format")
		if hasError {
			return exitError
		}
		return exitOK
	}

	needsFormat := false

	// Files are read and formatted concurrently. All output and all writes happen
	// in this loop, one file after another in the order of files, so that the
	// output does not change and nothing is written after a cancellation.
	format := func(path string) *formatter.Result {
		r := ruleOf(path)
		return formatter.FormatFileWith(r.engine(engine), path, r.kind)
	}
	results := ordered.Map(ctx, files, format)
	if writeFlag && sharesFile(files) {
		// The second name of a file must be read after the first one was written.
		results = ordered.Lazy(ctx, files, format)
	}

	next := 0
	for result, err := range results {
		// err is that of ctx. The first check also stops results that are ready.
		if canceled(ctx, stderr) || err != nil {
			return exitError
		}
		path := files[next]
		next++

		if result.Err != nil {
			cli.Writef(stderr, "skyfmt: %s: %v\n", path, result.Err)
			hasError = true
			continue
		}

		writeNote(stderr, result)
		changed := result.Changed()
		needsFormat = needsFormat || changed

		switch {
		case diffFlag:
			if changed {
				cli.Write(stdout, computeDiff(path, result.Original, result.Formatted))
			}
		case checkFlag:
			if changed {
				cli.Writeln(stdout, path)
			}
		case writeFlag:
			if changed {
				if err := replaceUnchanged(result); err != nil {
					cli.Writef(stderr, "skyfmt: %s: %v\n", path, err)
					hasError = true
				}
			}
		default:
			if len(files) > 1 {
				cli.Writef(stdout, "==> %s <==\n", path)
			}
			cli.WriteBytes(stdout, result.Formatted)
			if len(files) > 1 {
				cli.Writeln(stdout)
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

// sharesFile reports whether two of the paths are one file, such as a symlink
// and its target.
func sharesFile(paths []string) bool {
	// Only files with the same size and time are compared.
	type key struct{ size, modified int64 }
	seen := make(map[key][]os.FileInfo, len(paths))
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		k := key{info.Size(), info.ModTime().UnixNano()}
		if slices.ContainsFunc(seen[k], func(other os.FileInfo) bool { return os.SameFile(info, other) }) {
			return true
		}
		seen[k] = append(seen[k], info)
	}
	return false
}

// replaceUnchanged writes the formatted content unless the file changed after it
// was read. A save between this check and the rename can still be lost: a
// portable rename cannot compare the content it replaces.
func replaceUnchanged(result *formatter.Result) error {
	current, err := filekind.ReadRegularFile(result.Path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, result.Original) {
		return errors.New("the file changed while it was being formatted, so it was not written; run skyfmt again")
	}
	return atomicfile.Replace(result.Path, result.Formatted, 0o644)
}

// writeNote says that a file was not fully formatted, so that a passing check
// is not taken for a formatted layout.
func writeNote(stderr io.Writer, result *formatter.Result) {
	if result.Note != "" {
		cli.Writef(stderr, "skyfmt: %s: note: %s\n", result.Path, result.Note)
	}
}

// uniquePaths avoids processing the same lexical path twice, while retaining
// the first spelling for messages and diff headers.
func uniquePaths(paths []string) []string {
	seen := make(map[string][]string, len(paths))
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		key, err := filepath.Abs(path)
		if err != nil {
			key = filepath.Clean(path)
		}
		bucket := key
		if runtime.GOOS == "windows" {
			bucket = strings.ToLower(key)
		}
		duplicate := false
		for _, prior := range seen[bucket] {
			if prior == key {
				duplicate = true
				break
			}
			// Windows may have case-sensitive directories. Confirm identity
			// before treating differently cased names as the same file.
			first, firstErr := os.Stat(prior)
			second, secondErr := os.Stat(key)
			if firstErr == nil && secondErr == nil && os.SameFile(first, second) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		seen[bucket] = append(seen[bucket], key)
		result = append(result, path)
	}
	return result
}

func expandPathContext(ctx context.Context, path string, isSource func(path string) bool, excludes ...string) ([]string, error) {
	return filekind.ExpandPath(ctx, path, isSource, false, excludes...)
}

// computeDiff returns a unified diff between original and formatted content,
// or "" when they are equal. See diffutil.UnifiedFile for how the file is named.
func computeDiff(path string, original, formatted []byte) string {
	return diffutil.UnifiedFile(path, original, formatted)
}

func canceled(ctx context.Context, stderr io.Writer) bool {
	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skyfmt: %v\n", err)
		return true
	}
	return false
}
