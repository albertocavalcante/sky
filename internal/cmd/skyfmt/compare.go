package skyfmt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/diffutil"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
)

// compareStdin runs both engines against stdin and writes a divergence
// report to stdout. Returns exitOK when the engines agree (including when
// one returns ErrEngineDoesNotSupport, which is treated as a known
// abstention rather than disagreement). Returns exitNeedsFormat on any
// real divergence.
func compareStdin(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, kind filekind.Kind) int {
	src, err := io.ReadAll(stdin)
	if err != nil {
		cli.Writef(stderr, "skyfmt: reading stdin: %v\n", err)
		return exitError
	}
	if canceled(ctx, stderr) {
		return exitError
	}
	if kind == "" {
		kind = filekind.KindStarlark
	}
	status := reportCompare(ctx, stdout, stderr, "<stdin>", src, kind)
	if status == statusUnsupported {
		return exitOK
	}
	return status
}

// comparePaths walks each path (file or directory) and runs both engines
// on every Starlark file, accumulating a divergence summary.
//
// Exit code:
//
//	exitOK           — every file agreed
//	exitNeedsFormat  — at least one file diverged
//	exitError        — IO or unexpected error
func comparePaths(ctx context.Context, paths []string, stdout, stderr io.Writer, kind filekind.Kind, excludes ...string) int {
	var files []string
	discoveryErrors := 0
	for _, path := range paths {
		if canceled(ctx, stderr) {
			return exitError
		}
		expanded, err := expandPathContext(ctx, path, excludes...)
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
		fileKind := kind
		if fileKind == "" || fileKind == filekind.KindUnknown {
			fileKind = formatter.DetectKind(path)
		}
		status := reportCompare(ctx, stdout, stderr, path, src, fileKind)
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

// reportCompare runs both engines on src and writes a unified diff to
// stdout when they disagree.
func reportCompare(ctx context.Context, stdout, stderr io.Writer, path string, src []byte, kind filekind.Kind) int {
	btOut, btErr := formatter.Buildtools.Format(src, path, kind)
	cstOut, cstErr := formatter.CST.Format(src, path, kind)
	if canceled(ctx, stderr) {
		return exitError
	}

	switch {
	case btErr != nil && cstErr != nil:
		// Both engines refused the input. Symmetric refusal == agreement.
		// Most commonly this is malformed source both engines hate. We
		// don't escalate as divergent.
		return exitOK
	case errors.Is(cstErr, formatter.ErrEngineDoesNotSupport):
		// CST hasn't implemented this file kind yet. Not a divergence;
		// the migration tracker bucket.
		return statusUnsupported
	case btErr != nil:
		cli.Writef(stderr, "skyfmt: %s: buildtools failed: %v\n", path, btErr)
		return exitError
	case cstErr != nil:
		cli.Writef(stderr, "skyfmt: %s: cst failed: %v\n", path, cstErr)
		return exitError
	}

	if bytes.Equal(btOut, cstOut) {
		return exitOK
	}

	if err := writeUnifiedDiff(stdout, path, string(btOut), string(cstOut)); err != nil {
		cli.Writef(stderr, "skyfmt: %s: diff render failed: %v\n", path, err)
		return exitError
	}
	return exitNeedsFormat
}

// writeUnifiedDiff emits a unified diff with 3 lines of context (see
// diffutil.Unified). Header lines name the two
// engines so a reader scanning a batch of diffs can immediately tell
// which side is which.
func writeUnifiedDiff(w io.Writer, path, a, b string) error {
	_, err := io.WriteString(w, diffutil.Unified(path+" [buildtools]", path+" [cst]", []byte(a), []byte(b)))
	return err
}

// (former detectKindForCompare removed: it was buggy — always returned
// KindUnknown because it tried to read the kind back from a Result
// that doesn't carry one. Replaced by formatter.DetectKind, now
// exported.)
