package skyquery

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/cmd/skyquery/inspect"
	"github.com/albertocavalcante/sky/internal/starlark/query"
	"github.com/albertocavalcante/sky/internal/starlark/query/index"
	"github.com/albertocavalcante/sky/internal/starlark/query/output"
	"github.com/albertocavalcante/sky/internal/version"
)

// Exit codes
const (
	exitOK    = 0
	exitError = 1
)

// validateWorkspace checks that *workspace is a readable directory and
// replaces it with the symlink-resolved path: recursive discovery does not
// follow a symlink given as the root, so a linked workspace would otherwise
// index nothing.
func validateWorkspace(workspace *string) error {
	info, err := os.Stat(*workspace)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory")
	}
	f, err := os.Open(*workspace)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(1)
	if err != nil && err != io.EOF {
		return err
	}
	// A directory that is listable but not searchable (mode r--) lets the
	// listing succeed while every entry fails to stat or open.
	if len(names) > 0 {
		// Lstat: a dangling symlink is fine, and an entry removed
		// concurrently (ErrNotExist) is not a workspace problem.
		if _, err := os.Lstat(filepath.Join(*workspace, names[0])); errors.Is(err, fs.ErrPermission) {
			return err
		}
	}
	resolved, err := filepath.EvalSymlinks(*workspace)
	if err != nil {
		return err
	}
	*workspace = resolved
	return nil
}

// Run executes skyquery with the given arguments.
// Returns exit code.
func Run(args []string) int {
	cli.CollectLessOften()
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing. Cancellation stops
// discovery and indexing between files; an in-progress read, parse or query
// evaluation completes before cancellation can be observed.
func RunWithIO(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "compare" {
		if err := inspect.Run(ctx, args[1:], stdout, stderr); err != nil {
			cli.Writef(stderr, "skyquery compare: %q\n", err.Error())
			return exitError
		}
		return exitOK
	}
	var (
		outputFormat string
		workspace    string
		keepGoing    bool
		versionFlag  bool
	)

	fs := flag.NewFlagSet("skyquery", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&outputFormat, "output", "name", "output format: name, location, json, count")
	fs.StringVar(&workspace, "workspace", ".", "workspace root directory")
	fs.BoolVar(&keepGoing, "keep_going", false, "continue when a file or directory cannot be read or parsed")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skyquery [flags] <query>")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Queries Starlark sources. For host queries in a trusted workspace, see skyquery compare --help.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Output formats:")
		cli.Writeln(stderr, "  name      Names only, one per line (default)")
		cli.Writeln(stderr, "  location  File:line: name format")
		cli.Writeln(stderr, "  json      JSON output with full details")
		cli.Writeln(stderr, "  count     Count of results only")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Examples:")
		cli.Writeln(stderr, "  skyquery 'defs(//...)'                     # List all function definitions")
		cli.Writeln(stderr, "  skyquery 'loads(//internal/...)'           # List all loads in internal/")
		cli.Writeln(stderr, "  skyquery 'filter(\"^test_\", defs(//...))'   # Filter by pattern")
		cli.Writeln(stderr, "  skyquery --output=json 'defs(//...)'       # JSON output")
		cli.Writeln(stderr, "  skyquery --output=location 'calls(cc_library, //...)'  # Location format")
		cli.Writeln(stderr, "  skyquery --output=count 'files(//...)'     # Count only")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	if versionFlag {
		cli.Writef(stdout, "skyquery %s\n", version.String())
		return exitOK
	}

	// Validate output format
	format, err := output.ParseFormat(outputFormat)
	if err != nil {
		cli.Writef(stderr, "skyquery: %v\n", err)
		return exitError
	}

	// Get query string
	queryArgs := fs.Args()
	if len(queryArgs) == 0 {
		cli.Writeln(stderr, "skyquery: no query specified")
		fs.Usage()
		return exitError
	}
	if len(queryArgs) > 1 {
		cli.Writeln(stderr, "skyquery: only one query argument allowed")
		return exitError
	}

	queryStr := queryArgs[0]
	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skyquery: %v\n", err)
		return exitError
	}

	// An invalid workspace is a usage error, not a parse error: fail before
	// indexing so --keep_going cannot hide it.
	if err := validateWorkspace(&workspace); err != nil {
		cli.Writef(stderr, "skyquery: invalid workspace %q: %v\n", workspace, err)
		return exitError
	}

	// Create index
	idx := index.New(workspace)

	// Index files based on query pattern
	// For now, we index all files at workspace root
	// The engine will filter based on the query
	count, errs := idx.AddPatternContext(ctx, "//...")
	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skyquery: %v\n", err)
		return exitError
	}
	if len(errs) > 0 {
		for _, e := range errs {
			cli.Writef(stderr, "skyquery: warning: %v\n", e)
		}
		if !keepGoing {
			if count == 0 {
				cli.Writeln(stderr, "skyquery: no files indexed (use --keep_going to continue)")
			} else {
				cli.Writeln(stderr, "skyquery: some sources could not be read or parsed (use --keep_going to continue)")
			}
			return exitError
		}
	}

	// Create engine and evaluate query
	engine := query.NewEngine(idx)
	result, err := engine.EvalString(queryStr)
	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skyquery: %v\n", err)
		return exitError
	}
	if err != nil {
		cli.Writef(stderr, "skyquery: %v\n", err)
		return exitError
	}

	for _, w := range engine.Warnings() {
		cli.Writef(stderr, "skyquery: warning: %s\n", w)
	}

	// Wrap result for output formatting
	wrapped := &queryResultAdapter{
		query:  queryStr,
		result: result,
	}

	// Format and output results
	formatter := output.NewFormatterWithFormat(format)
	if err := formatter.Write(stdout, wrapped); err != nil {
		cli.Writef(stderr, "skyquery: %v\n", err)
		return exitError
	}

	return exitOK
}

// queryResultAdapter adapts query.Result to output.Result interface.
type queryResultAdapter struct {
	query  string
	result *query.Result
}

func (a *queryResultAdapter) Query() string {
	return a.query
}

func (a *queryResultAdapter) Items() []output.Item {
	items := make([]output.Item, len(a.result.Items))
	for i, item := range a.result.Items {
		items[i] = &queryItemAdapter{item: item}
	}
	return items
}

// queryItemAdapter adapts query.Item to output.Item interface.
type queryItemAdapter struct {
	item query.Item
}

func (a *queryItemAdapter) Type() string { return a.item.Type }
func (a *queryItemAdapter) Name() string { return a.item.Name }
func (a *queryItemAdapter) File() string { return a.item.File }
func (a *queryItemAdapter) Line() int    { return a.item.Line }
func (a *queryItemAdapter) Root() string { return a.item.Root }
func (a *queryItemAdapter) Offset() int  { return a.item.Offset }

// Implement optional interfaces for type-specific data
func (a *queryItemAdapter) Params() []string {
	if def, ok := a.item.Data.(*index.Def); ok {
		return def.Params
	}
	if def, ok := a.item.Data.(index.Def); ok {
		return def.Params
	}
	return nil
}

func (a *queryItemAdapter) Docstring() string {
	if def, ok := a.item.Data.(*index.Def); ok {
		return def.Docstring
	}
	if def, ok := a.item.Data.(index.Def); ok {
		return def.Docstring
	}
	return ""
}

func (a *queryItemAdapter) Module() string {
	if load, ok := a.item.Data.(*index.Load); ok {
		return load.Module
	}
	if load, ok := a.item.Data.(index.Load); ok {
		return load.Module
	}
	return ""
}

func (a *queryItemAdapter) Symbols() map[string]string {
	if load, ok := a.item.Data.(*index.Load); ok {
		return load.Symbols
	}
	if load, ok := a.item.Data.(index.Load); ok {
		return load.Symbols
	}
	return nil
}

func (a *queryItemAdapter) Function() string {
	if call, ok := a.item.Data.(*index.Call); ok {
		return call.Function
	}
	if call, ok := a.item.Data.(index.Call); ok {
		return call.Function
	}
	return ""
}

func (a *queryItemAdapter) Args() []output.Arg {
	var call index.Call
	switch data := a.item.Data.(type) {
	case *index.Call:
		call = *data
	case index.Call:
		call = data
	default:
		return nil
	}
	args := make([]output.Arg, len(call.Args))
	for i, arg := range call.Args {
		args[i] = output.Arg{Name: arg.Name, Unpack: arg.Unpack, Values: arg.Values}
		if arg.Values == nil {
			args[i].Values = []string{} // [] in JSON, not null
		}
	}
	return args
}
