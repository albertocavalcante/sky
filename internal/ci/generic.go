package ci

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/cli"
)

// GenericHandler outputs test results in a generic text format.
// Used as fallback for unsupported CI systems.
type GenericHandler struct {
	Config Config
	Name   string
}

// Handle processes test results for generic CI systems.
func (h *GenericHandler) Handle(results *TestResults, stdout, stderr io.Writer) error {
	if h.Config.Quiet {
		return nil
	}

	passed, failed, skipped, total := results.Summary()

	// Print summary
	cli.Writef(stdout, "Test Results (%s)\n", h.Name)
	cli.Writeln(stdout, strings.Repeat("=", 40))
	cli.Writef(stdout, "Passed:  %d\n", passed)
	cli.Writef(stdout, "Failed:  %d\n", failed)
	if len(results.SelectionErrors) > 0 {
		cli.Writef(stdout, "Selection errors: %d\n", len(results.SelectionErrors))
	}
	if skipped > 0 {
		cli.Writef(stdout, "Skipped: %d\n", skipped)
	}
	cli.Writef(stdout, "Total:   %d\n", total)

	if results.DurationMS > 0 {
		cli.Writef(stdout, "Duration: %s\n", results.Duration())
	}
	cli.Writeln(stdout)

	// Print failed tests
	if failed > 0 {
		cli.Writeln(stdout, "Failed Tests:")
		cli.Writeln(stdout, strings.Repeat("-", 40))
		for _, file := range results.Results {
			for _, test := range file.Tests {
				if !test.Passed {
					cli.Writef(stdout, "  %s::%s\n", filepath.Base(file.File), test.Name)
					if test.Error != "" {
						cli.Writef(stdout, "    %s\n", test.Error)
					}
				}
			}
		}
	}

	return nil
}
