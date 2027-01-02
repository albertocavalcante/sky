package tester

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/albertocavalcante/sky/internal/mdfence"
	"github.com/albertocavalcante/sky/internal/reportpath"
	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// Reporter formats test results for output.
type Reporter interface {
	// Report reports results for a single file.
	Report(w io.Writer, result *FileResult) error

	// ReportSummary reports the final summary.
	ReportSummary(w io.Writer, result *RunResult) error
}

// errWriter remembers the first write error and turns short writes into
// io.ErrShortWrite, so reporters can write freely and return the error once.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	e.err = err
	return n, err
}

// TextReporter outputs results in human-readable text format.
type TextReporter struct {
	// Verbose enables detailed output.
	Verbose bool

	// ShowDuration shows timing information.
	ShowDuration bool
}

// Report implements Reporter.
func (r *TextReporter) Report(w io.Writer, result *FileResult) error {
	if r.Verbose && result.Output != "" {
		if _, err := fmt.Fprintf(w, "FILE OUTPUT  %s\n", safeLogText(result.File)); err != nil {
			return err
		}
		for _, line := range strings.Split(strings.TrimSuffix(result.Output, "\n"), "\n") {
			if _, err := fmt.Fprintf(w, "    | %s\n", safeLogText(line)); err != nil {
				return err
			}
		}
	}
	if result.SetupError != nil {
		if _, err := fmt.Fprintf(w, "SETUP FAILED: %s\n  | %v\n", safeLogText(result.File), safeLogText(errorText(result.SetupError))); err != nil {
			return err
		}
		return nil
	}

	if len(result.Tests) > 0 {
		if _, err := fmt.Fprintf(w, "FILE  %s\n", safeLogText(result.File)); err != nil {
			return err
		}
	}

	for _, t := range result.Tests {
		// Determine status string
		var status string
		switch {
		case t.Skipped:
			status = "SKIP"
		case t.XPass:
			status = "XPASS"
		case t.XFail && t.Passed:
			status = "XFAIL"
		case t.Passed:
			status = "PASS"
		default:
			status = "FAIL"
		}

		if r.ShowDuration {
			if _, err := fmt.Fprintf(w, "%s  %s  (%s)\n", status, safeLogText(t.Name), t.Duration.Round(time.Millisecond)); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprintf(w, "%s  %s\n", status, safeLogText(t.Name)); err != nil {
				return err
			}
		}

		// Show skip reason if present
		if t.Skipped && t.SkipReason != "" {
			if _, err := fmt.Fprintf(w, "      | %s\n", safeLogText(t.SkipReason)); err != nil {
				return err
			}
		}

		// Show xfail reason if present
		if t.XFail && t.XFailReason != "" {
			if _, err := fmt.Fprintf(w, "      | %s\n", safeLogText(t.XFailReason)); err != nil {
				return err
			}
		}

		if !t.Passed && t.Error != nil && !t.XFail {
			// Indent error message
			errStr := errorText(t.Error)
			for _, line := range strings.Split(errStr, "\n") {
				if _, err := fmt.Fprintf(w, "      | %s\n", safeLogText(line)); err != nil {
					return err
				}
			}
		}

		if r.Verbose && t.Output != "" {
			if _, err := fmt.Fprintf(w, "      Output:\n"); err != nil {
				return err
			}
			for _, line := range strings.Split(t.Output, "\n") {
				if _, err := fmt.Fprintf(w, "        | %s\n", safeLogText(line)); err != nil {
					return err
				}
			}
		}
	}

	if result.TeardownError != nil {
		if _, err := fmt.Fprintf(w, "TEARDOWN FAILED: %s\n  | %v\n", safeLogText(result.File), safeLogText(errorText(result.TeardownError))); err != nil {
			return err
		}
	}

	return nil
}

// ReportSummary implements Reporter.
func (r *TextReporter) ReportSummary(w io.Writer, result *RunResult) error {
	passed, failed, files := result.Summary()
	total := passed + failed

	ew := &errWriter{w: w}
	_, _ = fmt.Fprintln(ew)
	_, _ = fmt.Fprintf(ew, "Results: %d passed, %d failed, %d total in %d file(s)\n",
		passed, failed, total, files)

	for _, problem := range result.SelectionErrors {
		_, _ = fmt.Fprintf(ew, "Selection error: %s\n", safeLogText(problem))
	}

	if r.ShowDuration {
		_, _ = fmt.Fprintf(ew, "Duration: %s\n", result.Duration.Round(time.Millisecond))
	}

	return ew.err
}

// JUnitReporter outputs results in JUnit XML format.
type JUnitReporter struct{}

// JUnit XML structures
type junitTestSuites struct {
	XMLName  xml.Name         `xml:"testsuites"`
	Suites   []junitTestSuite `xml:"testsuite"`
	Tests    int              `xml:"tests,attr"`
	Failures int              `xml:"failures,attr"`
	Skipped  int              `xml:"skipped,attr"`
	Errors   int              `xml:"errors,attr"`
	Time     string           `xml:"time,attr"`
}

type junitTestSuite struct {
	Name      string          `xml:"name,attr"`
	Tests     int             `xml:"tests,attr"`
	Failures  int             `xml:"failures,attr"`
	Skipped   int             `xml:"skipped,attr"`
	Errors    int             `xml:"errors,attr"`
	Time      string          `xml:"time,attr"`
	TestCases []junitTestCase `xml:"testcase"`
	Output    string          `xml:"system-out,omitempty"`
}

type junitTestCase struct {
	Name      string        `xml:"name,attr"`
	ClassName string        `xml:"classname,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
	Error     *junitError   `xml:"error,omitempty"`
	Skipped   *junitSkipped `xml:"skipped,omitempty"`
	Output    string        `xml:"system-out,omitempty"`
}

type junitSkipped struct {
	Message string `xml:"message,attr,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Content string `xml:",chardata"`
}

type junitError struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Content string `xml:",chardata"`
}

// Report implements Reporter (no-op for JUnit, all output in summary).
func (r *JUnitReporter) Report(_ io.Writer, _ *FileResult) error {
	// JUnit outputs everything in summary
	return nil
}

// ReportSummary implements Reporter.
func (r *JUnitReporter) ReportSummary(w io.Writer, result *RunResult) error {
	suites := junitTestSuites{
		Time: strconv.FormatFloat(result.Duration.Seconds(), 'f', -1, 64),
	}

	for _, fr := range result.Files {
		suite := junitTestSuite{
			Name:   fr.File,
			Output: fr.Output,
			Tests:  len(fr.Tests),
			Time:   strconv.FormatFloat(fr.Duration.Seconds(), 'f', -1, 64),
		}

		for _, t := range fr.Tests {
			tc := junitTestCase{
				Name:      t.Name,
				Output:    t.Output,
				ClassName: fr.File,
				Time:      strconv.FormatFloat(t.Duration.Seconds(), 'f', -1, 64),
			}

			switch {
			case t.Skipped:
				suite.Skipped++
				tc.Skipped = &junitSkipped{Message: t.SkipReason}
			case !t.Passed && t.Error != nil:
				suite.Failures++
				tc.Failure = &junitFailure{
					Message: t.Error.Error(),
					Type:    "AssertionError",
					Content: errorText(t.Error),
				}
			case !t.Passed && t.XPass:
				suite.Failures++
				msg := "unexpected pass (XPASS)"
				if t.XFailReason != "" {
					msg += ": " + t.XFailReason
				}
				tc.Failure = &junitFailure{
					Message: msg,
					Type:    "XPass",
					Content: msg,
				}
			}

			suite.TestCases = append(suite.TestCases, tc)
		}

		// Handle setup/teardown errors
		if fr.SetupError != nil {
			suite.Errors++
			suite.Tests++
			suite.TestCases = append(suite.TestCases, junitTestCase{
				Name:      "setup",
				ClassName: fr.File,
				Error: &junitError{
					Message: fr.SetupError.Error(),
					Type:    "SetupError",
					Content: errorText(fr.SetupError),
				},
			})
		}
		if fr.TeardownError != nil {
			suite.Errors++
			suite.Tests++
			suite.TestCases = append(suite.TestCases, junitTestCase{
				Name:      "teardown",
				ClassName: fr.File,
				Error: &junitError{
					Message: fr.TeardownError.Error(),
					Type:    "TeardownError",
					Content: errorText(fr.TeardownError),
				},
			})
		}

		suites.Suites = append(suites.Suites, suite)
		suites.Tests += suite.Tests
		suites.Failures += suite.Failures
		suites.Skipped += suite.Skipped
		suites.Errors += suite.Errors
	}

	if count := len(result.SelectionErrors); count > 0 {
		suite := junitTestSuite{
			Name:   "Test selection",
			Tests:  count,
			Errors: count,
		}
		for i, problem := range result.SelectionErrors {
			suite.TestCases = append(suite.TestCases, junitTestCase{
				Name: fmt.Sprintf("selection %d", i+1),
				Error: &junitError{
					Message: problem,
					Type:    "SelectionError",
					Content: problem,
				},
			})
		}
		suites.Suites = append(suites.Suites, suite)
		suites.Tests += count
		suites.Errors += count
	}

	ew := &errWriter{w: w}
	_, _ = fmt.Fprint(ew, xml.Header)
	enc := xml.NewEncoder(ew)
	enc.Indent("", "  ")
	if err := enc.Encode(suites); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(ew)
	return ew.err
}

// MarkdownReporter outputs results in GitHub-flavored Markdown format.
// Suitable for $GITHUB_STEP_SUMMARY.
type MarkdownReporter struct{}

// Report implements Reporter (summary-only; individual files are rendered in ReportSummary).
func (r *MarkdownReporter) Report(_ io.Writer, _ *FileResult) error {
	return nil
}

// ReportSummary implements Reporter.
func (r *MarkdownReporter) ReportSummary(w io.Writer, result *RunResult) error {
	passed, failed, files := result.Summary()
	total := passed + failed

	// Count skipped tests
	skipped := 0
	for _, fr := range result.Files {
		skipped += fr.SkippedCount()
	}

	ew := &errWriter{w: w}

	// Header
	_, _ = fmt.Fprintln(ew, "## Test Results")
	_, _ = fmt.Fprintln(ew)

	// Summary line
	_, _ = fmt.Fprintf(ew, "**%d tests** in %d files completed in **%s**\n",
		total, files, result.Duration.Round(time.Millisecond))
	_, _ = fmt.Fprintln(ew)

	// Status table
	_, _ = fmt.Fprintln(ew, "| Status | Count |")
	_, _ = fmt.Fprintln(ew, "|--------|-------|")
	_, _ = fmt.Fprintf(ew, "| ✓ Passed | %d |\n", passed)
	_, _ = fmt.Fprintf(ew, "| ✗ Failed | %d |\n", failed)
	_, _ = fmt.Fprintf(ew, "| - Skipped | %d |\n", skipped)
	_, _ = fmt.Fprintln(ew)

	if len(result.SelectionErrors) > 0 {
		_, _ = fmt.Fprintln(ew, "### Selection errors")
		_, _ = fmt.Fprintln(ew)
		for _, problem := range result.SelectionErrors {
			_, _ = fmt.Fprintf(ew, "- %s\n", mdfence.Code(problem))
		}
		_, _ = fmt.Fprintln(ew)
	}

	// Failed tests section
	if failed > 0 {
		_, _ = fmt.Fprintln(ew, "### Failed Tests")
		_, _ = fmt.Fprintln(ew)

		for _, fr := range result.Files {
			for _, t := range fr.Tests {
				// Skip passed, skipped, and expected failures
				if t.Passed || t.Skipped || (t.XFail && !t.XPass) {
					continue
				}

				_, _ = fmt.Fprintf(ew, "<details>\n")
				_, _ = fmt.Fprintf(ew, "<summary><code>%s</code></summary>\n", mdfence.HTMLText(fr.File+"::"+t.Name))
				_, _ = fmt.Fprintln(ew)
				var errStr string
				if t.Error != nil {
					errStr = errorText(t.Error)
				}
				fence := mdfence.Fence(errStr)
				_, _ = fmt.Fprintln(ew, fence)
				if errStr != "" {
					_, _ = fmt.Fprintln(ew, errStr)
				}
				_, _ = fmt.Fprintln(ew, fence)
				_, _ = fmt.Fprintln(ew)
				_, _ = fmt.Fprintln(ew, "</details>")
				_, _ = fmt.Fprintln(ew)
			}
		}
	}

	// Skipped tests section (if any)
	if skipped > 0 {
		_, _ = fmt.Fprintln(ew, "### Skipped Tests")
		_, _ = fmt.Fprintln(ew)

		for _, fr := range result.Files {
			for _, t := range fr.Tests {
				if !t.Skipped {
					continue
				}

				if t.SkipReason != "" {
					_, _ = fmt.Fprintf(
						ew,
						"- %s - %s\n",
						mdfence.Code(fr.File+"::"+t.Name),
						mdfence.HTMLText(t.SkipReason),
					)
				} else {
					_, _ = fmt.Fprintf(ew, "- %s\n", mdfence.Code(fr.File+"::"+t.Name))
				}
			}
		}
		_, _ = fmt.Fprintln(ew)
	}

	return ew.err
}

// JSONReporter outputs results in JSON format.
type JSONReporter struct{}

// Report implements Reporter (no-op for JSON, all output in summary).
func (r *JSONReporter) Report(_ io.Writer, _ *FileResult) error {
	// JSON outputs everything in summary
	return nil
}

// ReportSummary implements Reporter.
func (r *JSONReporter) ReportSummary(w io.Writer, result *RunResult) error {
	passed, failed, files := result.Summary()

	type jsonTest struct {
		Output      string  `json:"output,omitempty"`
		Name        string  `json:"name"`
		Skipped     bool    `json:"skipped"`
		SkipReason  string  `json:"skip_reason,omitempty"`
		XFail       bool    `json:"xfail"`
		XFailReason string  `json:"xfail_reason,omitempty"`
		XPass       bool    `json:"xpass"`
		Passed      bool    `json:"passed"`
		Duration    float64 `json:"duration_ms"`
		Error       string  `json:"error,omitempty"`
		Line        int     `json:"line,omitempty"`
		Expected    string  `json:"expected,omitempty"`
		Actual      string  `json:"actual,omitempty"`
	}

	type jsonFile struct {
		Output        string     `json:"output,omitempty"`
		File          string     `json:"file"`
		Duration      float64    `json:"duration_ms"`
		SetupError    string     `json:"setup_error,omitempty"`
		TeardownError string     `json:"teardown_error,omitempty"`
		Tests         []jsonTest `json:"tests"`
	}

	type jsonOutput struct {
		Passed          int        `json:"passed"`
		Failed          int        `json:"failed"`
		Total           int        `json:"total"`
		Files           int        `json:"files"`
		Duration        float64    `json:"duration_ms"`
		SelectionErrors []string   `json:"selection_errors,omitempty"`
		Results         []jsonFile `json:"results"`
	}

	// Count selection errors in the aggregate so older sky-ci versions also
	// reject an incomplete run. Per-file tests still describe only executed cases.
	failed += len(result.SelectionErrors)
	out := jsonOutput{
		SelectionErrors: result.SelectionErrors,
		Passed:          passed,
		Failed:          failed,
		Total:           passed + failed,
		Files:           files,
		Duration:        float64(result.Duration.Milliseconds()),
		Results:         []jsonFile{},
	}

	for _, fr := range result.Files {
		jf := jsonFile{
			File:     fr.File,
			Output:   fr.Output,
			Duration: float64(fr.Duration.Milliseconds()),
			Tests:    []jsonTest{},
		}
		if fr.SetupError != nil {
			jf.SetupError = errorText(fr.SetupError)
		}
		if fr.TeardownError != nil {
			jf.TeardownError = errorText(fr.TeardownError)
		}
		for _, t := range fr.Tests {
			jt := jsonTest{
				Name:        t.Name,
				Output:      t.Output,
				Skipped:     t.Skipped,
				SkipReason:  t.SkipReason,
				XFail:       t.XFail,
				XFailReason: t.XFailReason,
				XPass:       t.XPass,
				Passed:      t.Passed,
				Duration:    float64(t.Duration.Milliseconds()),
			}
			if t.Error != nil {
				jt.Error = errorText(t.Error)
				// Only link a frame in the reported test file. Loaded modules
				// can use unrelated paths or virtual filenames.
				if file, line := errorLocation(fr.File, t.Error); file == fr.File {
					jt.Line = line
				}
				var comparison *equalityFailure
				if errors.As(t.Error, &comparison) {
					jt.Expected = comparison.expected
					jt.Actual = comparison.actual
				}
			}
			jf.Tests = append(jf.Tests, jt)
		}
		out.Results = append(out.Results, jf)
	}

	// encoding/json escapes control characters as valid JSON (\u0007);
	// %q would emit Go-only escapes such as \a and \x00.
	ew := &errWriter{w: w}
	enc := json.NewEncoder(ew)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return err
	}
	return ew.err
}

// GitHubReporter outputs results as GitHub workflow commands.
// This enables native PR annotations without third-party actions.
// See: https://docs.github.com/en/actions/reference/workflow-commands-for-github-actions
type GitHubReporter struct{}

// Report implements Reporter.
func (r *GitHubReporter) Report(w io.Writer, result *FileResult) error {
	// Start a collapsible group for this file
	if _, err := fmt.Fprintf(w, "::group::%s\n", escapeGitHubMessage(result.File)); err != nil {
		return err
	}

	if result.SetupError != nil {
		// Output setup error as an error annotation
		if _, err := fmt.Fprintf(w, "::error file=%s,title=Setup Failed::%s\n",
			escapeGitHubValue(reportpath.Annotation(result.File)),
			escapeGitHubMessage(errorText(result.SetupError))); err != nil {
			return err
		}
	}

	for _, t := range result.Tests {
		switch {
		case t.Skipped:
			// Skipped tests as notices
			if t.SkipReason != "" {
				if _, err := fmt.Fprintf(w, "::notice file=%s,title=Skipped::%s - %s\n",
					escapeGitHubValue(reportpath.Annotation(result.File)),
					escapeGitHubMessage(t.Name),
					escapeGitHubMessage(t.SkipReason)); err != nil {
					return err
				}
			} else {
				if _, err := fmt.Fprintf(w, "::notice file=%s,title=Skipped::%s\n",
					escapeGitHubValue(reportpath.Annotation(result.File)),
					escapeGitHubMessage(t.Name)); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintf(w, "SKIP  %s\n", safeLogText(t.Name)); err != nil {
				return err
			}

		case t.XPass:
			// Unexpected pass is a failure
			if _, err := fmt.Fprintf(w, "::error file=%s,title=Unexpected Pass::%s passed but was expected to fail\n",
				escapeGitHubValue(reportpath.Annotation(result.File)),
				escapeGitHubMessage(t.Name)); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "XPASS %s\n", safeLogText(t.Name)); err != nil {
				return err
			}

		case t.XFail && t.Passed:
			// Expected failure that failed (success)
			if _, err := fmt.Fprintf(w, "XFAIL %s\n", safeLogText(t.Name)); err != nil {
				return err
			}

		case t.Passed:
			if _, err := fmt.Fprintf(w, "PASS  %s\n", safeLogText(t.Name)); err != nil {
				return err
			}

		default:
			// Failed test - extract line number if possible
			file, line := errorLocation(result.File, t.Error)
			errMsg := ""
			if t.Error != nil {
				errMsg = errorText(t.Error)
			}

			if line > 0 {
				if _, err := fmt.Fprintf(w, "::error file=%s,line=%d,title=Test Failed::%s\n",
					escapeGitHubValue(reportpath.Annotation(file)), line, escapeGitHubMessage(errMsg)); err != nil {
					return err
				}
			} else {
				if _, err := fmt.Fprintf(w, "::error file=%s,title=Test Failed::%s - %s\n",
					escapeGitHubValue(reportpath.Annotation(file)),
					escapeGitHubMessage(t.Name),
					escapeGitHubMessage(errMsg)); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintf(w, "FAIL  %s\n", safeLogText(t.Name)); err != nil {
				return err
			}
		}
	}

	if result.TeardownError != nil {
		if _, err := fmt.Fprintf(w, "::error file=%s,title=Teardown Failed::%s\n",
			escapeGitHubValue(reportpath.Annotation(result.File)),
			escapeGitHubMessage(errorText(result.TeardownError))); err != nil {
			return err
		}
	}

	if _, err := fmt.Fprintln(w, "::endgroup::"); err != nil {
		return err
	}

	return nil
}

// ReportSummary implements Reporter.
func (r *GitHubReporter) ReportSummary(w io.Writer, result *RunResult) error {
	passed, failed, files := result.Summary()
	total := passed + failed

	// Count skipped
	skipped := 0
	for _, fr := range result.Files {
		skipped += fr.SkippedCount()
	}

	ew := &errWriter{w: w}
	_, _ = fmt.Fprintln(ew)

	// Output summary
	if len(result.SelectionErrors) > 0 {
		for _, problem := range result.SelectionErrors {
			_, _ = fmt.Fprintf(ew, "::error title=Test selection::%s\n", escapeGitHubMessage(problem))
		}
		_, _ = fmt.Fprintf(ew, "Incomplete selection: %d passed, %d failed (%d skipped) in %d file(s)\n", passed, failed, skipped, files)
	} else if failed > 0 {
		_, _ = fmt.Fprintf(ew, "%s %d/%d tests failed (%d skipped) in %d file(s)\n",
			formatStatusMark(w, "✗", "31"), failed, total, skipped, files)
	} else {
		_, _ = fmt.Fprintf(ew, "%s %d tests passed (%d skipped) in %d file(s)\n",
			formatStatusMark(w, "✓", "32"), passed, skipped, files)
	}

	return ew.err
}

func formatStatusMark(w io.Writer, mark, sgr string) string {
	if useTerminalColor(w) {
		return "\x1b[" + sgr + "m" + mark + "\x1b[0m"
	}
	return mark
}

func useTerminalColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("SKY_NO_COLOR") == "1" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// errorText retains wrapped/joined error context while exposing Starlark frames.
func errorText(err error) string {
	return FormatError(err)
}

// FormatError preserves error context and includes the deepest Starlark trace
// from each branch of a wrapped or joined error.
func FormatError(err error) string {
	if err == nil {
		return ""
	}
	var traces []string
	var visit func(error) bool
	visit = func(current error) bool {
		if current == nil {
			return false
		}
		found := false
		if multi, ok := current.(interface{ Unwrap() []error }); ok {
			for _, child := range multi.Unwrap() {
				found = visit(child) || found
			}
		} else if child := errors.Unwrap(current); child != nil {
			found = visit(child)
		}
		if evalErr, ok := current.(*starlark.EvalError); ok && !found {
			traces = append(traces, evalErr.Backtrace())
			return true
		}
		return found
	}
	visit(err)
	if len(traces) == 0 {
		return err.Error()
	}
	return err.Error() + "\n" + strings.Join(traces, "\n")
}

// errorLocation returns the file and line that err has as a position: of the
// innermost call in Starlark code, or of a syntax or resolver error. Without one it
// returns defaultFile and 0. It does not read the message, which can name any file.
func errorLocation(defaultFile string, err error) (string, int) {
	var (
		evalErr     *starlark.EvalError
		syntaxErr   syntax.Error
		resolveErrs resolve.ErrorList
		resolveErr  resolve.Error
		positions   []syntax.Position
	)
	switch {
	case errors.As(err, &evalErr):
		for _, frame := range slices.Backward(evalErr.CallStack) {
			positions = append(positions, frame.Pos)
		}
	case errors.As(err, &syntaxErr):
		positions = append(positions, syntaxErr.Pos)
	case errors.As(err, &resolveErrs) && len(resolveErrs) > 0:
		positions = append(positions, resolveErrs[0].Pos)
	case errors.As(err, &resolveErr):
		positions = append(positions, resolveErr.Pos)
	}
	for _, pos := range positions {
		// A builtin has a name for a file and no line.
		if pos.Line > 0 && pos.Filename() != "" {
			return pos.Filename(), int(pos.Line)
		}
	}
	return defaultFile, 0
}

// safeLogText neutralizes GitHub's legacy command marker anywhere in a
// human-readable line and prevents embedded line breaks from starting a command.
func safeLogText(s string) string {
	s = strings.ReplaceAll(s, "##[", `#\x23[`)
	s = strings.ReplaceAll(s, "\r", `\r`)
	return strings.ReplaceAll(s, "\n", `\n`)
}

// escapeGitHubMessage escapes a message for GitHub workflow commands.
// See: https://github.com/actions/toolkit/blob/main/packages/core/src/command.ts
func escapeGitHubMessage(s string) string {
	s = strings.ReplaceAll(s, "%", "%25")
	s = strings.ReplaceAll(s, "\r", "%0D")
	s = strings.ReplaceAll(s, "\n", "%0A")
	return s
}

// escapeGitHubValue escapes a value for GitHub workflow command parameters.
func escapeGitHubValue(s string) string {
	s = strings.ReplaceAll(s, "%", "%25")
	s = strings.ReplaceAll(s, "\r", "%0D")
	s = strings.ReplaceAll(s, "\n", "%0A")
	s = strings.ReplaceAll(s, ":", "%3A")
	s = strings.ReplaceAll(s, ",", "%2C")
	return s
}
