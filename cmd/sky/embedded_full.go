//go:build sky_full

package main

import (
	"context"
	"io"

	"github.com/albertocavalcante/sky/internal/ci"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skycov"
	"github.com/albertocavalcante/sky/internal/cmd/skydap"
	"github.com/albertocavalcante/sky/internal/cmd/skydoc"
	"github.com/albertocavalcante/sky/internal/cmd/skyedit"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/cmd/skyls"
	"github.com/albertocavalcante/sky/internal/cmd/skyquery"
	"github.com/albertocavalcante/sky/internal/cmd/skyrepl"
	"github.com/albertocavalcante/sky/internal/cmd/skytest"
)

// batch prepares the process for a tool that reads many files and exits.
func batch(run EmbeddedTool) EmbeddedTool {
	return func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
		cli.CollectLessOften()
		return run(ctx, args, stdin, stdout, stderr)
	}
}

func init() {
	ciTool := func(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
		return ci.Run(args, stdin, stdout, stderr)
	}
	embeddedTools = map[string]EmbeddedTool{
		"edit": func(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
			return skyedit.Run(args, stdin, stdout, stderr)
		},
		// Core tools - accessed via aliases (sky fmt, sky lint, etc.)
		"fmt":   batch(skyfmt.RunWithIO),
		"lint":  batch(skylint.RunWithIO),
		"check": batch(skycheck.RunWithIO),
		"query": batch(skyquery.RunWithIO),
		"repl":  skyrepl.RunWithIO,
		"test":  skytest.RunWithIO,
		"doc":   skydoc.RunWithIO,
		"cov":   skycov.RunWithIO,
		"ci":    ciTool,
		"ls":    skyls.RunWithIO,
		"dap":   skydap.RunWithIO,

		// Full binary names for direct access
		"skyfmt":   batch(skyfmt.RunWithIO),
		"skylint":  batch(skylint.RunWithIO),
		"skycheck": batch(skycheck.RunWithIO),
		"skyquery": batch(skyquery.RunWithIO),
		"skyrepl":  skyrepl.RunWithIO,
		"skytest":  skytest.RunWithIO,
		"skydoc":   skydoc.RunWithIO,
		"skycov":   skycov.RunWithIO,
		"sky-ci":   ciTool,
		"skyls":    skyls.RunWithIO,
		"skydap":   skydap.RunWithIO,
	}
}
