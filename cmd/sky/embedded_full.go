//go:build sky_full

package main

import (
	"context"
	"io"

	"github.com/albertocavalcante/sky/internal/ci"
	"github.com/albertocavalcante/sky/internal/cmd/skycheck"
	"github.com/albertocavalcante/sky/internal/cmd/skycov"
	"github.com/albertocavalcante/sky/internal/cmd/skydap"
	"github.com/albertocavalcante/sky/internal/cmd/skydoc"
	"github.com/albertocavalcante/sky/internal/cmd/skyfmt"
	"github.com/albertocavalcante/sky/internal/cmd/skylint"
	"github.com/albertocavalcante/sky/internal/cmd/skyls"
	"github.com/albertocavalcante/sky/internal/cmd/skyquery"
	"github.com/albertocavalcante/sky/internal/cmd/skyrepl"
	"github.com/albertocavalcante/sky/internal/cmd/skytest"
)

func init() {
	ciTool := func(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
		return ci.Run(args, stdin, stdout, stderr)
	}
	embeddedTools = map[string]EmbeddedTool{
		// Core tools - accessed via aliases (sky fmt, sky lint, etc.)
		"fmt":   skyfmt.RunWithIO,
		"lint":  skylint.RunWithIO,
		"check": skycheck.RunWithIO,
		"query": skyquery.RunWithIO,
		"repl":  skyrepl.RunWithIO,
		"test":  skytest.RunWithIO,
		"doc":   skydoc.RunWithIO,
		"cov":   skycov.RunWithIO,
		"ci":    ciTool,
		"ls":    skyls.RunWithIO,
		"dap":   skydap.RunWithIO,

		// Full binary names for direct access
		"skyfmt":   skyfmt.RunWithIO,
		"skylint":  skylint.RunWithIO,
		"skycheck": skycheck.RunWithIO,
		"skyquery": skyquery.RunWithIO,
		"skyrepl":  skyrepl.RunWithIO,
		"skytest":  skytest.RunWithIO,
		"skydoc":   skydoc.RunWithIO,
		"skycov":   skycov.RunWithIO,
		"sky-ci":   ciTool,
		"skyls":    skyls.RunWithIO,
		"skydap":   skydap.RunWithIO,
	}
}
