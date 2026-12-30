//go:build tools

// Package nogo pins Bazel nogo analyzer dependencies in tools/nogo/go.mod so
// they stay out of the root go.mod.
package nogo

import (
	_ "github.com/kisielk/errcheck/errcheck"
	_ "github.com/timakin/bodyclose/passes/bodyclose"
	_ "golang.org/x/tools/go/analysis/passes/nilness"
	_ "golang.org/x/tools/go/analysis/passes/unusedwrite"
)
