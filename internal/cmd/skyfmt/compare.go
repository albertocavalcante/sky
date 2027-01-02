package skyfmt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/diffutil"

	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// comparison is the two ways to format that compare mode runs.
type comparison struct {
	a, b side
	// strict reports a file that both sides refuse as an error. Two engines that
	// refuse the same file agree, but someone who compares styles wants to know.
	strict bool
}

// side is one way to format.
type side struct {
	name   string
	format func(src []byte, path string, r rule) ([]byte, error)
}

// compareEngines returns the comparison of the two engines.
func compareEngines() comparison {
	sideOf := func(e formatter.Engine) side {
		return side{e.Name(), func(src []byte, path string, r rule) ([]byte, error) {
			return r.engine(e).Format(src, path, r.kind)
		}}
	}
	return comparison{a: sideOf(formatter.Buildtools), b: sideOf(formatter.CST)}
}

// compareStyles returns the comparison of two styles that an engine writes.
func compareStyles(engine formatter.Engine, a, b styleChoice) comparison {
	sideOf := func(c styleChoice) side {
		return side{c.name, func(src []byte, path string, r rule) ([]byte, error) {
			return c.apply(r).engine(engine).Format(src, path, r.kind)
		}}
	}
	return comparison{a: sideOf(a), b: sideOf(b), strict: true}
}

// compareStdin formats stdin in both ways and writes a divergence
// report to stdout. Returns exitOK when the results agree (including when
// one returns ErrEngineDoesNotSupport, which is treated as a known
// abstention rather than disagreement). Returns exitNeedsFormat on any
// real divergence.
func (c comparison) compareStdin(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, r rule) int {
	src, err := io.ReadAll(stdin)
	if err != nil {
		cli.Writef(stderr, "skyfmt: reading stdin: %v\n", err)
		return exitError
	}
	if canceled(ctx, stderr) {
		return exitError
	}
	status := c.report(ctx, stdout, stderr, stdinName, src, r)
	if status == statusUnsupported {
		return exitOK
	}
	return status
}

// comparePaths walks each path (file or directory) and formats in both ways
// every Starlark file, accumulating a divergence summary.
//
// Exit code:
//
//	exitOK           — every file agreed
//	exitNeedsFormat  — at least one file diverged
//	exitError        — IO or unexpected error
func (c comparison) comparePaths(ctx context.Context, paths []string, stdout, stderr io.Writer, ruleOf func(string) rule, isSource func(string) bool, excludes ...string) int {
	var files []string
	discoveryErrors := 0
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
			discoveryErrors++
		}
		files = append(files, expanded...)
	}
	files = uniquePaths(files)
	if len(files) == 0 {
		cli.Writeln(stderr, "skyfmt: no files to compare")
		if discoveryErrors > 0 {
			return exitError
		}
		return exitOK
	}

	var (
		divergent   int
		agreed      int
		unsupported int
		errored     int
	)
	errored = discoveryErrors
	for _, path := range files {
		if canceled(ctx, stderr) {
			return exitError
		}
		src, err := os.ReadFile(path)
		if err != nil {
			cli.Writef(stderr, "skyfmt: %s: %v\n", path, err)
			errored++
			continue
		}
		if canceled(ctx, stderr) {
			return exitError
		}
		status := c.report(ctx, stdout, stderr, path, src, ruleOf(path))
		switch status {
		case exitOK:
			agreed++
		case exitNeedsFormat:
			divergent++
		case exitError:
			errored++
		case statusUnsupported:
			unsupported++
		}
	}

	if canceled(ctx, stderr) {
		return exitError
	}

	// Summary always goes to stderr so stdout stays a clean diff stream.
	cli.Writef(stderr, "\nskyfmt compare: %d agreed, %d diverged, %d unsupported, %d errored\n",
		agreed, divergent, unsupported, errored)
	switch {
	case errored > 0:
		return exitError
	case divergent > 0:
		return exitNeedsFormat
	default:
		return exitOK
	}
}

// statusUnsupported is an internal compareStdin/comparePaths return value
// used only to keep accounting honest in the summary. It is mapped to
// exitOK at the process level.
const statusUnsupported = 99

// report formats src in both ways and writes a unified diff to stdout when
// the results differ.
func (c comparison) report(ctx context.Context, stdout, stderr io.Writer, path string, src []byte, r rule) int {
	aOut, aErr := c.a.format(src, path, r)
	bOut, bErr := c.b.format(src, path, r)
	if canceled(ctx, stderr) {
		return exitError
	}

	switch {
	case aErr != nil && bErr != nil && !c.strict:
		// Both engines refused the input. Symmetric refusal == agreement.
		// Most commonly this is malformed source both engines hate. We
		// don't escalate as divergent.
		return exitOK
	case errors.Is(bErr, formatter.ErrEngineDoesNotSupport):
		// CST hasn't implemented this file kind yet. Not a divergence;
		// the migration tracker bucket.
		return statusUnsupported
	case aErr != nil:
		cli.Writef(stderr, "skyfmt: %s: %s failed: %v\n", path, c.a.name, aErr)
		return exitError
	case bErr != nil:
		cli.Writef(stderr, "skyfmt: %s: %s failed: %v\n", path, c.b.name, bErr)
		return exitError
	}

	if bytes.Equal(aOut, bOut) {
		return exitOK
	}

	// The header names the two sides, so that a reader of many diffs knows which is which.
	diff := diffutil.Unified(path+" ["+c.a.name+"]", path+" ["+c.b.name+"]", aOut, bOut)
	if _, err := io.WriteString(stdout, diff); err != nil {
		cli.Writef(stderr, "skyfmt: %s: diff render failed: %v\n", path, err)
		return exitError
	}
	return exitNeedsFormat
}
