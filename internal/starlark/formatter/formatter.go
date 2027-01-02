// Package formatter provides Starlark file formatting.
//
// Formatting backends are pluggable via the Engine interface. The package
// ships two engines:
//
//   - Buildtools — the stable upstream bazel-contrib/buildtools-based engine
//     (currently Default; what skyfmt has shipped to date)
//   - CST — the native Roslyn-style stack built on starlark-cst-go +
//     bazel-cst-go + buck2-cst-go + starlark-format-go (opt-in via --engine=cst)
//
// Package-level Format/FormatFile/FormatFileWithKind delegate to Default.
// Callers that need a specific engine call its Format directly:
//
//	out, err := formatter.CST.Format(src, path, kind)
//
// or use FormatWith to thread an explicit engine through the file APIs:
//
//	res := formatter.FormatFileWith(formatter.CST, path)
//
// See engine.go for the contract and DIFFERENCES between engines.
package formatter

import (
	"os"
	"sync"

	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatstyle"
)

// defaultClassifier is constructed once and reused across DetectKind calls.
// The compare-mode loop hits this on every file in the corpus; allocating
// a fresh classifier per call was wasteful.
var (
	defaultClassifierOnce sync.Once
	defaultClassifier     *classifier.DefaultClassifier
)

func sharedClassifier() *classifier.DefaultClassifier {
	defaultClassifierOnce.Do(func() {
		defaultClassifier = classifier.NewDefaultClassifier()
	})
	return defaultClassifier
}

// Result represents the outcome of formatting a file.
type Result struct {
	// Path is the file path (empty for stdin).
	Path string
	// Original is the original content.
	Original []byte
	// Formatted is the formatted content.
	Formatted []byte
	// Err is any error that occurred during formatting.
	Err error
	// Engine is the name of the engine that produced Formatted. Empty when
	// Err is set before the engine ran.
	Engine string
	// Note tells the user that the layout was not formatted, and why. It is
	// empty if the file was fully formatted.
	Note string
}

// Changed returns true if the file content was changed by formatting.
func (r *Result) Changed() bool {
	if r.Err != nil {
		return false
	}
	if len(r.Original) != len(r.Formatted) {
		return true
	}
	for i := range r.Original {
		if r.Original[i] != r.Formatted[i] {
			return true
		}
	}
	return false
}

// Format formats src using the Default engine.
//
// Equivalent to formatter.Default.Format(src, path, kind). Provided for
// backward compatibility with existing callers.
func Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	return Default.Format(src, path, kind)
}

// FormatWith formats src using the supplied engine.
func FormatWith(engine Engine, src []byte, path string, kind filekind.Kind) ([]byte, error) {
	return engine.Format(src, path, kind)
}

// InStyle returns the engine that writes in a style.
func InStyle(engine Engine, style formatstyle.Style) Engine {
	if style.TightClosing {
		engine = TightClosing(engine)
	}
	return engine
}

// FormatFile reads a file, formats it with Default, and returns the result.
// The file kind is auto-detected from the filename using the default
// classifier.
func FormatFile(path string) *Result {
	return FormatFileWithKind(path, "")
}

// FormatFileWithKind reads a file, formats it with Default using the
// specified kind, and returns the result. If kind is empty, it is
// auto-detected from the filename.
func FormatFileWithKind(path string, kind filekind.Kind) *Result {
	return FormatFileWith(Default, path, kind)
}

// FormatFileWith reads a file and formats it with the supplied engine.
// If kind is empty or KindUnknown, it is auto-detected from path.
func FormatFileWith(engine Engine, path string, kind filekind.Kind) *Result {
	src, err := os.ReadFile(path)
	if err != nil {
		return &Result{Path: path, Err: err}
	}
	if kind == "" || kind == filekind.KindUnknown {
		kind = detectKind(path)
	}

	return FormatSource(engine, src, path, kind)
}

// FormatSource formats src with the supplied engine. Unlike FormatWith it also
// returns the note for the user.
func FormatSource(engine Engine, src []byte, path string, kind filekind.Kind) *Result {
	result := &Result{Path: path, Original: src, Engine: engine.Name()}
	if e, ok := engine.(interface {
		format(src []byte, path string, kind filekind.Kind) ([]byte, string, error)
	}); ok {
		result.Formatted, result.Note, result.Err = e.format(src, path, kind)
		if result.Note != "" {
			result.Engine = CST.Name()
		}
	} else {
		result.Formatted, result.Err = engine.Format(src, path, kind)
	}
	return result
}

// DetectKind uses the default classifier to detect the file kind from a
// path. Returns KindUnknown on any classification error.
//
// Exported so CLIs and tools can do kind-aware dispatch without
// duplicating the classifier wiring.
func DetectKind(path string) filekind.Kind {
	classification, err := sharedClassifier().Classify(path)
	if err != nil {
		return filekind.KindUnknown
	}
	return classification.FileKind
}

// detectKind is the unexported alias kept for the package-internal call
// sites that pre-date DetectKind. New code should use DetectKind.
func detectKind(path string) filekind.Kind {
	return DetectKind(path)
}
