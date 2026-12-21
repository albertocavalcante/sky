package skydoc

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/docgen"
	"github.com/albertocavalcante/sky/internal/version"
)

// Run executes skydoc with the given arguments.
// Returns exit code.
func Run(args []string) int {
	return RunWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO allows custom IO for embedding/testing.
func RunWithIO(ctx context.Context, args []string, _ io.Reader, stdout, stderr io.Writer) int {
	var (
		outputFlag  string
		formatFlag  string
		privateFlag bool
		titleFlag   string
		tocFlag     bool
		versionFlag bool
	)

	fs := flag.NewFlagSet("skydoc", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&outputFlag, "o", "", "output file (default: stdout)")
	fs.StringVar(&formatFlag, "format", "markdown", "output format: markdown, json")
	fs.BoolVar(&privateFlag, "private", false, "include private symbols (starting with _)")
	fs.StringVar(&titleFlag, "title", "", "document title (default: filename)")
	fs.BoolVar(&tocFlag, "toc", true, "include table of contents")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skydoc [flags] <file.star>")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Generate documentation from Starlark files.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Extracts docstrings and generates formatted documentation.")
		cli.Writeln(stderr, "Supports Python-style docstrings with Args:, Returns:, etc.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Flags:")
		fs.PrintDefaults()
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Examples:")
		cli.Writeln(stderr, "  skydoc lib.star                    # Print markdown to stdout")
		cli.Writeln(stderr, "  skydoc -o docs/lib.md lib.star     # Write to file")
		cli.Writeln(stderr, "  skydoc -format json lib.star       # JSON output")
		cli.Writeln(stderr, "  skydoc -private lib.star           # Include private symbols")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Docstring format:")
		cli.Writeln(stderr, "  def my_func(name, count=1):")
		cli.Writeln(stderr, "      \"\"\"Short description.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "      Longer description here.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "      Args:")
		cli.Writeln(stderr, "          name: The name parameter.")
		cli.Writeln(stderr, "          count: How many times (default: 1).")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "      Returns:")
		cli.Writeln(stderr, "          A result string.")
		cli.Writeln(stderr, "      \"\"\"")
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if versionFlag {
		cli.Writef(stdout, "skydoc %s\n", version.String())
		return 0
	}

	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	if fs.NArg() != 1 {
		cli.Writeln(stderr, "skydoc: expected exactly one file argument")
		fs.Usage()
		return 2
	}

	filename := fs.Arg(0)

	// Read source file
	src, err := os.ReadFile(filename)
	if err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	// Extract documentation
	opts := docgen.Options{
		IncludePrivate: privateFlag,
	}
	doc, err := docgen.ExtractFile(filename, src, opts)
	if err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	// Render fully in memory; validate the format before touching the output.
	var buf bytes.Buffer
	switch formatFlag {
	case "markdown", "md":
		mdOpts := docgen.MarkdownOptions{
			Title:                  titleFlag,
			IncludeTableOfContents: tocFlag,
		}
		if err := docgen.RenderMarkdown(&buf, doc, mdOpts); err != nil {
			cli.Writef(stderr, "skydoc: %v\n", err)
			return 1
		}

	case "json":
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			cli.Writef(stderr, "skydoc: %v\n", err)
			return 1
		}

	default:
		cli.Writef(stderr, "skydoc: unknown format %q (use markdown or json)\n", formatFlag)
		return 2
	}

	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	if outputFlag == "" {
		if _, err := stdout.Write(buf.Bytes()); err != nil {
			cli.Writef(stderr, "skydoc: %v\n", err)
			return 1
		}
		return 0
	}

	// Ensure output directory exists
	dir := filepath.Dir(outputFlag)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			cli.Writef(stderr, "skydoc: %v\n", err)
			return 1
		}
	}
	if err := ctx.Err(); err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	if err := writeFileAtomic(outputFlag, buf.Bytes()); err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	return 0
}

// writeFileAtomic atomically replaces path, preserving an existing file's
// permission bits and honoring the umask for a new one.
func writeFileAtomic(path string, data []byte) error {
	return atomicfile.Replace(path, data, 0o666)
}
