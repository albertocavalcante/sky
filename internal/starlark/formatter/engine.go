package formatter

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// validateSource rejects malformed UTF-8 before either parser handles it.
func validateSource(src []byte, path string) error {
	if !utf8.Valid(src) {
		return fmt.Errorf("parsing %s: invalid UTF-8", path)
	}
	// Buildtools' printer indexes a byte-sized table for escaped runes. Avoid
	// sending invalid non-ASCII escapes to it; raw strings and doubled
	// backslashes remain valid. The cheap scan avoids lexing ordinary files.
	suspicious := false
	for i := 0; i+1 < len(src); i++ {
		if src[i] == '\\' && src[i+1] >= utf8.RuneSelf {
			suspicious = true
			break
		}
	}
	if !suspicious {
		return nil
	}
	tokens, _ := lexer.Lex(src)
	for _, token := range tokens {
		if token.Kind != syntax.KindString && token.Kind != syntax.KindBytes && token.Kind != syntax.KindFString {
			continue
		}
		quote := strings.IndexAny(token.Text, "\"'")
		if quote < 0 || strings.ContainsAny(token.Text[:quote], "rR") {
			continue
		}
		for i := quote + 1; i+1 < len(token.Text); i++ {
			if token.Text[i] == '\\' {
				i++
				if token.Text[i] >= utf8.RuneSelf {
					return fmt.Errorf("parsing %s: invalid non-ASCII escape", path)
				}
			}
		}
	}
	return nil
}

// Engine is a pluggable formatting backend. Different implementations let
// callers compare outputs (compare mode) and provide a clean migration
// path when adopting a new formatter.
//
// Engines are stateless and safe for concurrent use. Implementations
// should be value types so consumers can pass them around cheaply.
type Engine interface {
	// Name returns the engine identifier used by --engine flags and logs.
	// Examples: "buildtools", "cst".
	Name() string

	// Format formats src using this engine's rules. path is informational
	// (used in diagnostics); kind selects the file-type-specific parsing
	// and formatting policy.
	Format(src []byte, path string, kind filekind.Kind) ([]byte, error)
}

// ErrEngineDoesNotSupport is returned by Format when an engine has no
// implementation for the given file kind. Callers handling this error
// usually fall back to a different engine.
var ErrEngineDoesNotSupport = errors.New("formatter: engine does not support this file kind")

// ErrInvalidFormattedOutput means the formatter could not produce parseable
// output from an accepted input. Callers must not write the result.
var ErrInvalidFormattedOutput = errors.New("formatter: invalid formatted output")

// Default is the engine selected when no explicit engine is requested.
//
// It is Buildtools for now. CST still gives a different result for some files
// that are not formatted yet: for example, in a BUCK file it does not move a
// late load to the top or sort a list with "# keep sorted". Making CST the
// default today would change what users of skyfmt get. The table in
// docs/website/src/content/docs/tools/skyfmt.mdx compares the two on BUCK
// files, and format/buildifier/DIFFERENCES.md in bazel-cst-go lists the gaps of
// the Bazel formatter.
//
// Override by passing an explicit engine via formatter.FormatWith or the
// skyfmt -engine flag.
//
// For a plain Starlark file that buildtools cannot read, see defaultEngine.
var Default Engine = defaultEngine{}

// Engines returns the engines registered in this build, keyed by Name().
// Useful for CLIs that surface --engine help.
func Engines() map[string]Engine {
	return map[string]Engine{
		Buildtools.Name(): Buildtools,
		CST.Name():        CST,
	}
}
