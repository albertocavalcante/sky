// Package classifier provides interfaces and types for classifying Starlark files.
package classifier

import (
	"fmt"
	"strings"

	"github.com/albertocavalcante/sky/internal/reportpath"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Classification represents the result of classifying a file path.
type Classification struct {
	// Dialect is the name of the dialect (e.g., "bazel", "buck2", "starlark").
	Dialect string

	// FileKind is the kind of file within the dialect.
	FileKind filekind.Kind

	// ConfigPath is an optional path to the config file that determined this classification.
	// For example, the path to a MODULE.bazel that indicates this is a Bazel workspace.
	ConfigPath string

	// Reason says what decided Dialect. It is the zero value if the classifier does
	// not say it.
	Reason Reason

	// Unsure means that Dialect is a guess, because something says that the file may
	// belong to another host. A finding may still be told, but a fix that is right
	// only for Dialect may break the file.
	Unsure bool

	// Ownership describes the evidence for the standalone file's dialect.
	// This is independent of the policy for fixes, which still uses Unsure.
	Ownership string
}

// Reason is what decided the dialect of a file.
type Reason struct {
	// By is "name" for the file name, "flag", "rule", "definition" for a pattern of a
	// dialect file, "default" or "marker".
	By string `json:"by"`
	// File is the configuration with the rule or default, the dialect file, or the
	// marker file.
	File string `json:"file,omitempty"`
	// Rule is the key of the rule in File, such as "dialect.rules[0]".
	Rule string `json:"rule,omitempty"`
	// Conflict lists marker files of several hosts in one directory. They cancel each
	// other out, so the file name decided.
	Conflict []string `json:"conflict,omitempty"`
}

// SayWhose is the way out if marker files of two hosts are in one directory.
const SayWhose = "set [dialect] in the config or use --dialect to say whose files these are"

// ConflictNote says that marker files of two hosts leave open whose some of the files
// are, or returns "". It shows the marker files of the first such directory by name.
func ConflictNote(reasons []Reason, name func(path string) string) string {
	var files []string // of the first directory
	dirs := make(map[string]bool)
	for _, r := range reasons {
		if len(r.Conflict) == 0 {
			continue
		}
		dirs[r.Conflict[0]] = true
		if files == nil {
			for _, path := range r.Conflict {
				files = append(files, name(path))
			}
		}
	}
	if files == nil {
		return ""
	}
	more := ""
	if len(dirs) > 1 {
		more = fmt.Sprintf(" (one of %d such directories)", len(dirs))
	}
	return "found " + strings.Join(files, " and ") + more + ", so .bzl and BUILD files there are only taken for Bazel's; " + SayWhose
}

// FileDialect is the dialect of one file and the reason, as tools report it.
type FileDialect struct {
	Path      string        `json:"path"`
	Dialect   string        `json:"dialect"`
	Kind      filekind.Kind `json:"kind"`
	Ownership string        `json:"ownership"`
	Reason    Reason        `json:"reason"`
}

// NewFileDialect returns the entry of a report for the file at path. The files in
// the reason, which Classify finds by their full path, get their reportpath.Name.
func NewFileDialect(path string, class Classification) FileDialect {
	reason := class.Reason
	reason.File = reportpath.Name(reason.File)
	reason.Conflict = nil
	for _, file := range class.Reason.Conflict {
		reason.Conflict = append(reason.Conflict, reportpath.Name(file))
	}
	return FileDialect{
		Path: path, Dialect: class.Dialect, Kind: class.FileKind,
		Ownership: class.Ownership, Reason: reason,
	}
}

// Classifier determines the dialect and file kind for a given path.
type Classifier interface {
	// Classify returns the classification for a file path.
	// The path may be absolute or workspace-relative.
	// Returns an error if the path cannot be classified.
	Classify(path string) (Classification, error)

	// SupportsDialect returns true if this classifier handles the named dialect.
	SupportsDialect(dialect string) bool
}

// Discoverer is an optional capability of a classifier that knows more Starlark
// files than package filekind.
type Discoverer interface {
	// IsSource reports whether a walk of a directory should read the file at path.
	IsSource(path string) bool
}

// IsSource asks cls, if it is a Discoverer, and otherwise package filekind.
// Template files are always excluded from automatic directory discovery.
func IsSource(cls Classifier, path string) bool {
	if filekind.IsTemplateFile(path) {
		return false
	}
	if d, ok := cls.(Discoverer); ok {
		return d.IsSource(path)
	}
	return filekind.IsStarlarkFile(path)
}

// ClassifierFunc is a function type that implements Classifier.
type ClassifierFunc func(path string) (Classification, error)

// Classify implements the Classifier interface.
func (f ClassifierFunc) Classify(path string) (Classification, error) {
	return f(path)
}

// SupportsDialect always returns true for ClassifierFunc.
// Override this if dialect filtering is needed.
func (f ClassifierFunc) SupportsDialect(dialect string) bool {
	return true
}

// ChainClassifier chains multiple classifiers, trying each in order.
type ChainClassifier struct {
	classifiers []Classifier
}

// NewChainClassifier creates a classifier that tries each classifier in order.
func NewChainClassifier(classifiers ...Classifier) *ChainClassifier {
	return &ChainClassifier{classifiers: classifiers}
}

// Classify tries each classifier in order until one succeeds.
func (c *ChainClassifier) Classify(path string) (Classification, error) {
	var lastErr error
	for _, cl := range c.classifiers {
		class, err := cl.Classify(path)
		if err == nil && class.FileKind != filekind.KindUnknown {
			return class, nil
		}
		if err == nil {
			continue
		}
		lastErr = err
	}
	if lastErr != nil {
		return Classification{}, lastErr
	}
	return Classification{
		Dialect:  "starlark",
		FileKind: filekind.KindUnknown,
	}, nil
}

// SupportsDialect returns true if any classifier supports the dialect.
func (c *ChainClassifier) SupportsDialect(dialect string) bool {
	for _, cl := range c.classifiers {
		if cl.SupportsDialect(dialect) {
			return true
		}
	}
	return false
}
