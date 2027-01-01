//go:build sky_no_lint_checks

package skylint

import (
	"context"
	"io"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

const checksAvailable = false

func loadChecks(_ context.Context, _ *linter.Registry, config *linter.Config, _ []*linter.Rule, _, _ bool, _ io.Writer) error {
	if len(config.Checks) > 0 {
		return errChecksUnavailable
	}
	return nil
}
