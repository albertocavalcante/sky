package skydoc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.starlark.net/syntax"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectnames"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/predeclared"
	"github.com/albertocavalcante/sky/internal/starlark/docgen"
	"github.com/albertocavalcante/sky/internal/starlark/source"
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
		dialectFlag string
	)

	fs := flag.NewFlagSet("skydoc", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&outputFlag, "o", "", "output file, different from the input (default: stdout)")
	fs.StringVar(&formatFlag, "format", "markdown", "output format: markdown, json")
	fs.BoolVar(&privateFlag, "private", false, "include private symbols (starting with _)")
	fs.StringVar(&titleFlag, "title", "", "document title (default: filename)")
	fs.BoolVar(&tocFlag, "toc", true, "include table of contents")
	fs.BoolVar(&versionFlag, "version", false, "print version and exit")

	fs.Func("dialect", choice.FlagHelp, func(value string) error {
		dialectFlag = value
		return choice.CheckFlag(value)
	})

	fs.Usage = func() {
		cli.Writeln(stderr, "Usage: skydoc [flags] <file.star>")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Generate documentation from Starlark files.")
		cli.Writeln(stderr)
		cli.Writeln(stderr, "Extracts docstrings and generates formatted documentation.")
		cli.Writeln(stderr, "Supports Python-style docstrings with Args:, Returns:, etc.")
		cli.Writeln(stderr, "Shows type annotations, an extension that is not in the Starlark spec,")
		cli.Writeln(stderr, "in files of a dialect that has them, such as Bazel's and Buck2's .bzl files.")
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
	// Only a file that standard Starlark refuses reads differently from one
	// dialect to another, so for any other no config is read and no marker file is
	// looked for, unless --dialect asks for something that has to be checked.
	var env builtins.Environment
	var files string
	var envErr error
	if dialectFlag != "" {
		if env, files, envErr = environment(filename, dialectFlag, stderr); envErr != nil {
			cli.Writef(stderr, "skydoc: %v\n", envErr)
			return 1
		}
	}
	doc, err := docgen.ExtractFile(filename, src, opts)
	var serr syntax.Error
	if errors.As(err, &serr) {
		clean := source.WithoutBOM(src)
		if dialectFlag == "" {
			env, files, envErr = environment(filename, dialectFlag, stderr)
		}
		switch {
		case envErr != nil && extended(filename, clean):
			cli.Writef(stderr, "skydoc: %v\n", envErr)
			return 1
		case envErr != nil: // a syntax error, whatever the config says
		case env.Types != builtins.NoTypes:
			opts.Types = env.Types
			doc, err = docgen.ExtractFile(filename, src, opts)
		default:
			if told := annotation.Refuse(filename, clean, serr, files); told != error(serr) {
				err = fmt.Errorf("%w%s", told, predeclared.TypesHint(predeclared.Provider{}, filename))
			}
		}
	}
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

	input, err := os.Stat(filename)
	if err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}
	output, err := os.Stat(outputFlag)
	if errors.Is(err, os.ErrNotExist) {
		// For a new file the atomic writer uses the cleaned directory.
		// Even "missing/../lib.star" can replace an existing lib.star.
		output, err = os.Stat(filepath.Clean(outputFlag))
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}
	if err == nil && os.SameFile(input, output) {
		cli.Writeln(stderr, "skydoc: -o points to the input file. Choose a different output file.")
		return 2
	}

	if err := writeFileAtomic(outputFlag, buf.Bytes()); err != nil {
		cli.Writef(stderr, "skydoc: %v\n", err)
		return 1
	}

	return 0
}

// extended reports whether a file that standard Starlark refuses has syntax that
// an extension allows, so that its dialect decides. First finds annotations. The
// "..." in the type of a cast, which is Bazel's, shows only by parsing.
func extended(filename string, src []byte) bool {
	if _, annotated := annotation.First(filename, src); annotated {
		return true
	}
	_, err := annotation.Parse(syntax.LegacyFileOptions(), filename, src, 0, annotation.Bazel)
	return err == nil
}

// environment returns what the dialect of a file defines, and names the files of
// that dialect and kind. The dialect is chosen as for every tool: by the file
// name, --dialect, the [dialect] config or the nearest marker file.
func environment(filename, dialectFlag string, stderr io.Writer) (builtins.Environment, string, error) {
	var none builtins.Environment
	// Without a flag, or with one that the [dialect] table can define, the table
	// of the project counts. It is read without running any code.
	var project choice.Project
	if dialectFlag == "" || choice.NeedsTable(dialectFlag) {
		var err error
		if project, err = choice.FindProject(""); err != nil {
			return none, "", fmt.Errorf("failed to load config: %w", err)
		}
		if project.Unread != nil {
			if dialectFlag == "" {
				return none, "", fmt.Errorf("failed to load config: %w (--dialect=bazel, buck2 or starlark works without it)", project.Unread)
			}
			cli.Writef(stderr, "skydoc: warning: %v; its dialects are not used\n", project.Unread)
		}
		if project.Ignored != "" {
			cli.Writef(stderr, "skydoc: note: %s is not run, so its dialects are not used (use --dialect, or replace it by a sky.toml)\n", project.Ignored)
		}
	}
	dialects, err := choice.New(dialectFlag, project.Table, project.Path, choice.NewMarkers())
	if err != nil {
		return none, "", err
	}
	if note := dialects.NameFiles([]string{filename}); note != "" {
		cli.Writef(stderr, "skydoc: %s\n", note)
	}
	for _, warning := range dialects.Warnings() {
		cli.Writef(stderr, "skydoc: warning: %s\n", warning)
	}
	class, err := dialects.Classify(filename)
	if err != nil {
		return none, "", fmt.Errorf("classifying %s: %w", filename, err)
	}
	env, _ := dialectnames.Provider{Set: dialects.Defined()}.Environment(class.Dialect, class.FileKind)
	return env, env.Describe(class.Dialect, class.FileKind), nil
}

// writeFileAtomic atomically replaces path, preserving an existing file's
// permission bits and honoring the umask for a new one.
func writeFileAtomic(path string, data []byte) error {
	return atomicfile.Replace(path, data, 0o666)
}
