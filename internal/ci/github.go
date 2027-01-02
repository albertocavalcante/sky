package ci

import (
	"bytes"
	"errors"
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

	return appendChecked(summaryPath, func(w io.Writer) error {
		return h.writeSummaryTo(w, results)
	})
}

func (h *GitHubHandler) writeSummaryTo(w io.Writer, results *TestResults) error {
	var buf bytes.Buffer
	passed, failed, skipped, total := results.Summary()

	// Header
	buf.WriteString("## 🧪 Starlark Test Results\n\n")

	// Summary table
	buf.WriteString("| Status | Count |\n")
	buf.WriteString("|--------|-------|\n")
	fmt.Fprintf(&buf, "| ✅ Passed | %d |\n", passed)
	fmt.Fprintf(&buf, "| ❌ Failed | %d |\n", failed)
	if skipped > 0 {
		fmt.Fprintf(&buf, "| ⏭️ Skipped | %d |\n", skipped)
	}
	fmt.Fprintf(&buf, "| **Total** | **%d** |\n\n", total)

	if len(results.SelectionErrors) > 0 {
		buf.WriteString("### Selection errors\n\n")
		for _, problem := range results.SelectionErrors {
			fmt.Fprintf(&buf, "- %s\n", mdfence.Code(problem))
		}
		buf.WriteByte('\n')
	}

	// Duration
	if results.DurationMS > 0 {
		fmt.Fprintf(&buf, "⏱️ Duration: %s\n\n", results.Duration())
	}

	// Failed tests details
	if failed > 0 {
		buf.WriteString("<details>\n")
		buf.WriteString("<summary>❌ Failed Tests</summary>\n\n")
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
		fmt.Fprintf(&buf, "%s\n%s%s\n", fence, body.String(), fence)
		buf.WriteString("</details>\n")
	}

	_, err := w.Write(buf.Bytes())
	return err
}

// writeOutputs writes action outputs to $GITHUB_OUTPUT.
func (h *GitHubHandler) writeOutputs(results *TestResults) error {
	outputPath := os.Getenv("GITHUB_OUTPUT")
	if outputPath == "" {
		return nil // Not in GitHub Actions
	}

	return appendChecked(outputPath, func(w io.Writer) error {
		return h.writeOutputsTo(w, results)
	})
}

func (h *GitHubHandler) writeOutputsTo(w io.Writer, results *TestResults) error {
	var buf bytes.Buffer
	passed, failed, _, _ := results.Summary()

	fmt.Fprintf(&buf, "passed=%d\n", passed)
	fmt.Fprintf(&buf, "failed=%d\n", failed+len(results.SelectionErrors))
	if len(results.SelectionErrors) == 0 {
		fmt.Fprintf(&buf, "coverage=%.1f\n", h.Config.Coverage)
	}

	_, err := w.Write(buf.Bytes())
	return err
}

func appendChecked(path string, write func(io.Writer) error) (err error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, f.Close())
	}()

	return write(f)
}

// EscapeData escapes a workflow command message.
func EscapeData(s string) string {
	return annotation.EscapeData(s)
}

// EscapeProperty escapes a workflow command property value.
func EscapeProperty(s string) string {
	return annotation.EscapeProperty(s)
}
