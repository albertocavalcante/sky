package ci

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/sky/internal/ci/annotation"
	"github.com/albertocavalcante/sky/internal/cli"
	"github.com/albertocavalcante/sky/internal/mdfence"
	"github.com/albertocavalcante/sky/internal/reportpath"
)

// GitHubHandler outputs test results in GitHub Actions format.
type GitHubHandler struct {
	Config Config
}

// Handle processes test results for GitHub Actions.
func (h *GitHubHandler) Handle(results *TestResults, stdout, stderr io.Writer) error {
	// Output annotations for test failures
	if h.Config.Annotations && !h.Config.Quiet {
		h.writeAnnotations(results, stdout)
	}

	// Write job summary to $GITHUB_STEP_SUMMARY
	if h.Config.Summary {
		if err := h.writeSummary(results); err != nil {
			cli.Writef(stderr, "sky-ci: warning: writing summary: %v\n", err)
		}
	}

	// Write outputs to $GITHUB_OUTPUT
	if err := h.writeOutputs(results); err != nil {
		cli.Writef(stderr, "sky-ci: warning: writing outputs: %v\n", err)
	}

	return nil
}

// writeAnnotations outputs GitHub workflow commands for PR annotations.
func (h *GitHubHandler) writeAnnotations(results *TestResults, w io.Writer) {
	for _, problem := range results.SelectionErrors {
		cli.Writef(w, "::error title=Test selection::%s\n", EscapeData(problem))
	}
	for _, file := range results.Results {
		for _, test := range file.Tests {
			if test.Passed {
				continue
			}
			errMsg := test.Error
			if errMsg == "" {
				errMsg = "test failed"
			}
			cli.Writef(w, "::error file=%s::%s\n",
				EscapeProperty(reportpath.Annotation(file.File)),
				EscapeData(test.Name+": "+errMsg))
		}
	}
}

// writeSummary writes Markdown summary to $GITHUB_STEP_SUMMARY.
func (h *GitHubHandler) writeSummary(results *TestResults) error {
	summaryPath := os.Getenv("GITHUB_STEP_SUMMARY")
	if summaryPath == "" {
		return nil // Not in GitHub Actions
	}

	f, err := os.OpenFile(summaryPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	passed, failed, skipped, total := results.Summary()

	// Header
	cli.Writeln(f, "## 🧪 Starlark Test Results")
	cli.Writeln(f)

	// Summary table
	cli.Writeln(f, "| Status | Count |")
	cli.Writeln(f, "|--------|-------|")
	cli.Writef(f, "| ✅ Passed | %d |\n", passed)
	cli.Writef(f, "| ❌ Failed | %d |\n", failed)
	if skipped > 0 {
		cli.Writef(f, "| ⏭️ Skipped | %d |\n", skipped)
	}
	cli.Writef(f, "| **Total** | **%d** |\n", total)
	cli.Writeln(f)

	if len(results.SelectionErrors) > 0 {
		cli.Writeln(f, "### Selection errors")
		cli.Writeln(f)
		for _, problem := range results.SelectionErrors {
			cli.Writef(f, "- %s\n", mdfence.Code(problem))
		}
		cli.Writeln(f)
	}

	// Duration
	if results.DurationMS > 0 {
		cli.Writef(f, "⏱️ Duration: %s\n", results.Duration())
		cli.Writeln(f)
	}

	// Failed tests details
	if failed > 0 {
		cli.Writeln(f, "<details>")
		cli.Writeln(f, "<summary>❌ Failed Tests</summary>")
		cli.Writeln(f)
		var body strings.Builder
		for _, file := range results.Results {
			for _, test := range file.Tests {
				if !test.Passed {
					fmt.Fprintf(&body, "%s::%s\n", filepath.Base(file.File), test.Name)
					if test.Error != "" {
						fmt.Fprintf(&body, "  %s\n", test.Error)
					}
				}
			}
		}
		fence := mdfence.Fence(body.String())
		cli.Writef(f, "%s\n%s%s\n", fence, body.String(), fence)
		cli.Writeln(f, "</details>")
	}

	return nil
}

// writeOutputs writes action outputs to $GITHUB_OUTPUT.
func (h *GitHubHandler) writeOutputs(results *TestResults) error {
	outputPath := os.Getenv("GITHUB_OUTPUT")
	if outputPath == "" {
		return nil // Not in GitHub Actions
	}

	f, err := os.OpenFile(outputPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	passed, failed, _, _ := results.Summary()

	// GITHUB_OUTPUT is opened for the lifetime of the action and
	// writes can't be meaningfully recovered from here, so explicitly
	// discard the (n, err) returns.
	cli.Writef(f, "passed=%d\n", passed)
	cli.Writef(f, "failed=%d\n", failed+len(results.SelectionErrors))
	if len(results.SelectionErrors) == 0 {
		cli.Writef(f, "coverage=%.1f\n", h.Config.Coverage)
	}

	return nil
}

// EscapeData escapes a workflow command message.
func EscapeData(s string) string {
	return annotation.EscapeData(s)
}

// EscapeProperty escapes a workflow command property value.
func EscapeProperty(s string) string {
	return annotation.EscapeProperty(s)
}
