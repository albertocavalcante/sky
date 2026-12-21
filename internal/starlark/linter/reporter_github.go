package linter

import (
	"fmt"
	"io"
	"strings"

	"github.com/albertocavalcante/sky/internal/ci/annotation"
)

// GitHubReporter outputs findings in GitHub Actions annotation format.
// Format: ::warning file={file},line={line},col={col}::{message}
// See: https://docs.github.com/en/actions/using-workflows/workflow-commands-for-github-actions
type GitHubReporter struct{}

// NewGitHubReporter creates a new GitHub Actions reporter.
func NewGitHubReporter() *GitHubReporter {
	return &GitHubReporter{}
}

// Report implements the Reporter interface for GitHub Actions output.
func (r *GitHubReporter) Report(w io.Writer, result *Result) error {
	// Sort findings by file, then line, then column
	sortedFindings := make([]Finding, len(result.Findings))
	copy(sortedFindings, result.Findings)
	sortFindings(sortedFindings)

	// Output each finding as a GitHub Actions annotation
	for _, finding := range sortedFindings {
		if err := r.reportFinding(w, finding); err != nil {
			return err
		}
	}

	// Report file errors as errors
	for _, fileErr := range result.Errors {
		location := ""
		if fileErr.Path != "" {
			location = " file=" + annotation.EscapeProperty(fileErr.Path)
		}
		if _, err := fmt.Fprintf(w, "::error%s::%s\n", location, annotation.EscapeData(fmt.Sprintf("Failed to process file: %v", fileErr.Err))); err != nil {
			return err
		}
	}

	return nil
}

// reportFinding outputs a single finding in GitHub Actions annotation format.
func (r *GitHubReporter) reportFinding(w io.Writer, f Finding) error {
	// Determine the annotation level based on severity
	level := r.severityToLevel(f.Severity)

	// Build the annotation
	// Format: ::{level} file={file},line={line},col={col},title={title}::{message}
	title := fmt.Sprintf("%s (%s)", f.Rule, f.Category)
	if f.Rule == "" {
		title = f.Category
	}
	if title == "" {
		title = "lint"
	}

	var properties []string
	if f.FilePath != "" {
		properties = append(properties, "file="+annotation.EscapeProperty(f.FilePath))
	}
	if f.Line > 0 {
		properties = append(properties, fmt.Sprintf("line=%d", f.Line))
		if f.EndLine > f.Line {
			properties = append(properties, fmt.Sprintf("endLine=%d", f.EndLine))
		} else {
			if f.Column > 0 {
				properties = append(properties, fmt.Sprintf("col=%d", f.Column))
			}
			if f.Column > 0 && f.EndColumn > f.Column {
				properties = append(properties, fmt.Sprintf("endColumn=%d", f.EndColumn))
			}
		}
	}
	properties = append(properties, "title="+annotation.EscapeProperty(title))
	_, err := fmt.Fprintf(w, "::%s %s::%s\n", level, strings.Join(properties, ","), annotation.EscapeData(f.Message))
	return err
}

// severityToLevel converts a Severity to a GitHub Actions annotation level.
func (r *GitHubReporter) severityToLevel(s Severity) string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInfo, SeverityHint:
		// GitHub Actions only supports error, warning, and notice
		return "notice"
	default:
		return "notice"
	}
}
