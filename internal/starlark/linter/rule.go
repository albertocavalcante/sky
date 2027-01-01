// Package linter provides a configurable Starlark linter with extensible rules.
package linter

import (
	"context"
	"reflect"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/validator"
)

// Severity represents the severity level of a lint finding.
// Re-export from validator for convenience.
type Severity = validator.Severity

// Severity constants re-exported from validator.
const (
	SeverityError   = validator.SeverityError
	SeverityWarning = validator.SeverityWarning
	SeverityInfo    = validator.SeverityInfo
	SeverityHint    = validator.SeverityHint
)

// Rule defines a single lint rule.
// Inspired by Go's analysis.Analyzer interface.
type Rule struct {
	// Name is the unique kebab-case identifier (e.g., "unused-load").
	Name string

	// Doc is a one-line description of what this rule checks.
	Doc string

	// URL is an optional link to detailed documentation.
	URL string

	// Category groups related rules (e.g., "correctness", "style", "performance").
	Category string

	// Severity is the default severity for findings from this rule.
	Severity Severity

	// AutoFix indicates whether this rule can automatically fix issues.
	AutoFix bool

	// DisabledByDefault keeps a rule discoverable but requires explicit enablement.
	DisabledByDefault bool

	// ExactEnable keeps the rule disabled by default and requires its exact
	// name to enable it. Broad selectors may still disable it.
	ExactEnable bool

	// Dialects restricts a rule to named classifier dialects. Empty means all.
	Dialects []string

	// ExceptDialects names classifier dialects that the rule does not fit.
	ExceptDialects []string

	// FileKinds specifies which file kinds this rule applies to.
	// An empty slice means the rule applies to all file kinds.
	FileKinds []filekind.Kind

	// MatchesPath optionally restricts this rule to selected file paths.
	MatchesPath func(string) bool

	// Requires lists rules that must run before this rule.
	// Used for horizontal dependencies (same file, different rules).
	// Requirements that are not in the set of enabled rules are skipped when
	// ordering rules (they impose no ordering); ResultOf is then unavailable.
	Requires []*Rule

	// Run is the function that executes this rule.
	// It receives a Pass with context and reports findings via Pass.Report.
	// The returned value can be used by dependent rules via Pass.ResultOf.
	Run func(*Pass) (any, error)
}

// Pass provides context to a running rule.
type Pass struct {
	// Context carries cancellation for long-running rules. May be nil in
	// direct unit tests, in which case rules treat it as uncanceled.
	Context context.Context

	// File is the parsed AST of the file being linted.
	File *build.File

	// FilePath is the path to the file being linted.
	FilePath string

	// FileKind is the detected kind of the file (BUILD, bzl, etc.).
	FileKind filekind.Kind

	// Dialect is the classifier's host dialect for this file.
	Dialect string

	// DialectUnsure means that Dialect is a guess. A fix that only works for that
	// host must be withheld: see Finding.FixWithheld.
	DialectUnsure bool

	// Content is the source of the file without a leading byte order mark.
	// The driver moves findings back to positions in the original file.
	Content []byte

	// ReadFile reads a dependency relative to the permitted workspace root.
	// It rejects paths and symlinks outside that root; nil disables disk reads.
	// The function is valid only while the rule is running.
	ReadFile func(string) ([]byte, error)

	// ReadState is ReadFile that also returns the state of the file that it read,
	// or, with an error, whether there is none. It may be nil.
	ReadState func(string) ([]byte, FileState, error)

	// FileState looks at a file without reading it, which is much cheaper. While it
	// returns a known state that ReadState returned, ReadFile returns the same. It is
	// nil on systems where a file can change without a trace.
	FileState func(string) FileState

	// ReadRoot is the directory that ReadFile reads below, or "" if it reads
	// nothing. ReadFile gives the same files for each Pass of a run with this root.
	ReadRoot string

	// LoadCacheBytes is about how much memory the rules may use, all together, to
	// keep loaded files for the next files of the run. 0 means that they keep none.
	LoadCacheBytes int64

	// Config holds per-rule configuration options.
	Config RuleConfig

	// Report is called to report a finding.
	Report func(Finding)

	// ResultOf returns the result of a required rule.
	// Only valid for rules listed in the current rule's Requires.
	ResultOf func(*Rule) any

	// inOrder is nil if the files are linted one after another; see InOrder.
	inOrder func(func())

	// shared has one value of each type; see Shared.
	shared map[reflect.Type]any

	// runShared has one value of each type; see RunShared.
	runShared map[reflect.Type]any
}

// InOrder calls f, which has an effect outside the Pass, such as printing. Driver.Run
// lints several files at the same time, but calls these functions one at a time, in the
// order of the files. It calls f at once if all files before this one are done, so a rule
// that hangs still shows what it printed. Otherwise f waits, and is left out if the run
// ends before. f must not call InOrder.
func (p *Pass) InOrder(f func()) {
	if p.inOrder == nil {
		f()
		return
	}
	p.inOrder(f)
}

// Shared returns the value of type T that the rules of one lint of one file
// share, and creates it for the first rule that asks. The rules of a file run one
// after another, so the value needs no lock. Each package should use a type of
// its own. In a Pass that no driver made, nothing is shared.
func Shared[T any](p *Pass, create func() T) T {
	key := reflect.TypeFor[T]()
	if value, ok := p.shared[key]; ok {
		return value.(T)
	}
	value := create()
	if p.shared != nil {
		p.shared[key] = value
	}
	return value
}

// RunShared is Shared for many files of one call of the driver. Driver.Run lints
// several files at the same time and has a value for each of its workers. The files
// that share a value are linted one after another, so it needs no lock. An editor
// makes one call for each lint, so nothing in the value outlives an edit.
func RunShared[T any](p *Pass, create func() T) T {
	key := reflect.TypeFor[T]()
	if value, ok := p.runShared[key]; ok {
		return value.(T)
	}
	value := create()
	if p.runShared != nil {
		p.runShared[key] = value
	}
	return value
}

// RuleConfig holds per-rule configuration options.
type RuleConfig struct {
	// Severity overrides the rule's default severity when SeverityOverride is
	// set. SeverityError is the zero value, so the flag is what tells an
	// explicit "error" apart from "not configured".
	Severity Severity

	// SeverityOverride reports whether Severity was explicitly configured.
	SeverityOverride bool

	// Options holds rule-specific configuration.
	Options map[string]any
}

// Finding represents a lint diagnostic.
type Finding struct {
	// FilePath is the path to the file containing this finding.
	FilePath string

	// Severity is the severity of this finding.
	Severity Severity

	// Message is a human-readable description of the issue.
	Message string

	// Line is the 1-based line number where the issue starts.
	Line int

	// Column is the 1-based column number where the issue starts.
	Column int

	// EndLine is the 1-based line number where the issue ends.
	EndLine int

	// EndColumn is the 1-based column number where the issue ends.
	EndColumn int

	// Rule is the name of the rule that produced this finding.
	Rule string

	// Category is the category of the rule.
	Category string

	// Replacement is an optional suggested fix.
	Replacement *Replacement

	// FixWithheld means that there is a fix, but that it could break the file if the
	// dialect, which is a guess, is wrong. Replacement is nil then.
	FixWithheld bool

	// source is captured by the driver for fixes, so byte offsets are never
	// applied to a different version of the file.
	source *fixSource
}

type fixSource struct{ content []byte }

// Replacement represents a suggested fix for a finding.
type Replacement struct {
	// Content is the replacement text.
	Content string

	// Start is the byte offset where the replacement starts.
	Start int

	// End is the byte offset where the replacement ends.
	End int

	// ScopeStart and ScopeEnd hold the source range that the fix was computed
	// for, which can be larger than the replaced one: a fix that also changes
	// the layout of a statement needs the rest of the statement as it is. No
	// other fix may change the scope in the same pass. The scope is not set if
	// ScopeEnd is 0.
	ScopeStart, ScopeEnd int
}

// scope returns the source range that other fixes must leave alone.
func (r *Replacement) scope() (start, end int) {
	if r.ScopeEnd == 0 {
		return r.Start, r.End
	}
	return min(r.Start, r.ScopeStart), max(r.End, r.ScopeEnd)
}

// Result represents the outcome of linting one or more files.
type Result struct {
	// Sources retains the exact source snapshots that produced Findings.
	Sources map[string][]byte
	// Dialects has the classification of every file by path.
	Dialects map[string]classifier.Classification
	// Files is the number of files that were linted.
	Files int

	// Findings is the list of all findings.
	Findings []Finding

	// Errors is the list of files that could not be linted.
	Errors []FileError
}

// FileError represents an error that occurred while linting a file.
type FileError struct {
	// Path is the path to the file.
	Path string

	// Err is the error that occurred.
	Err error
}

// HasErrors returns true if any finding has error severity.
func (r *Result) HasErrors() bool {
	for _, f := range r.Findings {
		if f.Severity == SeverityError {
			return true
		}
	}
	return false
}

// HasWarnings returns true if any finding has warning or error severity.
func (r *Result) HasWarnings() bool {
	for _, f := range r.Findings {
		if f.Severity == SeverityError || f.Severity == SeverityWarning {
			return true
		}
	}
	return false
}

// ErrorCount returns the number of findings with error severity.
func (r *Result) ErrorCount() int {
	count := 0
	for _, f := range r.Findings {
		if f.Severity == SeverityError {
			count++
		}
	}
	return count
}

// WarningCount returns the number of findings with warning severity.
func (r *Result) WarningCount() int {
	count := 0
	for _, f := range r.Findings {
		if f.Severity == SeverityWarning {
			count++
		}
	}
	return count
}
