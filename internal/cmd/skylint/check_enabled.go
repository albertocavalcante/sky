//go:build !sky_no_lint_checks

package skylint

import (
	"context"
	"io"
	"slices"

	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/starcheck"
)

const checksAvailable = true

// loadChecks gives each check that is on the code of the project, unless plugins
// is false, and then says how many did not run.
func loadChecks(ctx context.Context, registry *linter.Registry, config *linter.Config, unrun []*linter.Rule, plugins, fixes bool, stderr io.Writer) error {
	if len(config.Checks) == 0 {
		return nil
	}
	enabled, err := registry.EnabledRules()
	if err != nil {
		return err
	}
	var checks []linter.Check
	var placeholders []*linter.Rule
	for i, check := range config.Checks {
		if slices.Contains(enabled, unrun[i]) {
			checks, placeholders = append(checks, check), append(placeholders, unrun[i])
		}
	}
	if len(checks) == 0 {
		return nil
	}
	if !plugins {
		cli.Writef(stderr, "skylint: note: %d check(s) of the project did not run (--plugins=false)\n", len(checks))
		return nil
	}
	rules, err := starcheck.Rules(ctx, config.ChecksDir, checks, starcheck.Options{
		Print: func(message string) { cli.Writeln(stderr, message) },
		Fixes: fixes,
	})
	if err != nil {
		return err
	}
	for i, rule := range rules {
		placeholders[i].Doc, placeholders[i].Run = rule.Doc, rule.Run
	}
	return nil
}
