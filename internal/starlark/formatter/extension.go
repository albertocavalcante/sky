package formatter

import (
	"fmt"

	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
)

// AllowWhile returns the engine that also formats while statements. Extension, not in
// the Starlark spec, which reserves the word: starlark-go has it by option, off by
// default. A dialect file can switch it on; Bazel and Buck2 have none. The buildtools
// parser cannot read it, so AllowWhile does not change that engine.
func AllowWhile(engine Engine) Engine {
	switch e := engine.(type) {
	case cstEngine:
		e.while = true
		return e
	case defaultEngine:
		e.while = true
		return e
	case tightClosing:
		return tightClosing{AllowWhile(e.Engine)}
	}
	return engine
}

// refuseExtensions returns an error for the first use of an extension that the engine
// must not format. The CST parser reads every extension without a diagnostic. This is
// the only place that refuses one. The others are formatted in every kind of file.
func (e cstEngine) refuseExtensions(parsed parser.Tree, src []byte, path string) error {
	if e.while {
		return nil
	}
	for _, use := range syntax.FindExtensions(parsed.Root()) {
		if use.Extension == syntax.ExtensionWhile {
			line, column := position(src, use.Span.Start)
			return fmt.Errorf("parsing %s: %s:%d:%d: while is not in the Starlark spec, and the dialect of this file does not allow it", path, path, line, column)
		}
	}
	return nil
}
