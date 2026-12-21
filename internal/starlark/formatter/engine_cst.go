package formatter

import (
	"bytes"
	"fmt"

	bazel "github.com/albertocavalcante/bazel-cst-go"
	bzlbuildifier "github.com/albertocavalcante/bazel-cst-go/format/buildifier"
	buck2buildifier "github.com/albertocavalcante/buck2-cst-go/format/buildifier"
	"github.com/albertocavalcante/starlark-cst-go/parser"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	neutral "github.com/albertocavalcante/starlark-format-go"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// CST is the formatter built on the native Roslyn-style starlark-cst-go +
// bazel-cst-go + buck2-cst-go + starlark-format-go + starlark-refactor-go
// stack.
//
// HEURISTIC — file-kind dispatch table.
//
//	What it does: maps sky's filekind.Kind to one of three formatter
//	handlers:
//	  - bazel-cst-go/format/buildifier (Bazel-flavored opinionated
//	    pipeline matching buildifier's output for BUILD/MODULE/.bzl)
//	  - buck2-cst-go/format/buildifier (Buck2-flavored opinionated
//	    pipeline — same 7 dialect-agnostic passes as Bazel, sans the
//	    MODULE.bazel-specific ones)
//	  - starlark-format-go/Neutral (spec-only — trivia normalisation,
//	    no opinionated reformats)
//
//	Why this particular dispatch: both Bazel and Buck2 files now get
//	full buildifier-style formatting. The two dialects share the same
//	dialect-agnostic refactor passes (load sorting, quote
//	normalization, attribute ordering, trailing-comma insertion,
//	line reflow at 79 cols, comment-block spacing) via
//	starlark-refactor-go; only MODULE.bazel-specific passes live in
//	bazel-cst-go. Files outside both dialects (generic .star,
//	skylark-internal, unknown) get Neutral.
//
//	Why deferred (no per-path inference for *.bzl ambiguity): we
//	could try harder to detect Buck2-ness from .bzl content
//	(presence of `prelude_rules` calls, `bxl_main`, etc.). Not worth
//	the complexity for v0; sky's classifier already does the Bazel-
//	vs-Buck2 distinction by file location.
//
//	Source-of-truth pointer: engine_test.go pins each dispatch case
//	(BUILD → buildifier, BUCK → buildifier (Buck2), .star → neutral).
//
// See bazel-cst-go/format/buildifier/DIFFERENCES.md for what the Bazel
// path does NOT yet do relative to upstream buildifier; Buck2 inherits
// the same gaps via the shared starlark-refactor-go pipeline.
var CST Engine = cstEngine{}

type cstEngine struct{}

func (cstEngine) Name() string { return "cst" }

func (cstEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	// The underlying parser recovers a tree even for broken syntax. Reject
	// errors before any rewriting so an in-place format cannot damage it.
	parsed := parser.ParseFile(src)
	for _, diagnostic := range parsed.Diagnostics() {
		if diagnostic.Severity == syntax.SeverityError {
			return nil, fmt.Errorf("parsing %s: syntax error at byte %d: %s", path, diagnostic.Span.Start, diagnostic.Message)
		}
	}

	// A file with only ASCII whitespace contains no statements or comments.
	// Canonicalize it to the same empty output as an empty source, so repeating
	// formatting cannot remove another round of trivia.
	if len(bytes.Trim(src, " \t\r\n")) == 0 {
		return src[:0], nil
	}

	var out []byte
	var err error
	var mode string
	switch kind {
	case filekind.KindBUILD,
		filekind.KindWORKSPACE,
		filekind.KindMODULE,
		filekind.KindBzl,
		filekind.KindBzlmod:
		mode = "bazel-buildifier"
		var bazelKind bazel.FileType
		switch kind {
		case filekind.KindBUILD:
			bazelKind = bazel.FileTypeBUILD
		case filekind.KindWORKSPACE:
			bazelKind = bazel.FileTypeWorkspace
		case filekind.KindMODULE:
			bazelKind = bazel.FileTypeModule
		case filekind.KindBzl, filekind.KindBzlmod:
			bazelKind = bazel.FileTypeBzl
		}
		out, err = (bzlbuildifier.Formatter{FileType: bazelKind}).Format(parsed.SyntaxTree(), src)
	case filekind.KindBUCK, filekind.KindBzlBuck:
		mode = "buck2-buildifier"
		out, err = (buck2buildifier.Formatter{}).Format(parsed.SyntaxTree(), src)
	default:
		mode = "neutral"
		out, err = (neutral.Neutral{}).Format(parsed.SyntaxTree(), src)
	}
	if err != nil {
		return nil, fmt.Errorf("cst/%s: %w", mode, err)
	}
	if err := verifyComparisonBindings(src, out, path); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	// Match buildifier's EOF convention. Make a copy when adjusting the
	// suffix because the formatter may return a slice of the original source.
	trimmed := bytes.TrimRight(out, " \t\r\n")
	if len(out) == len(trimmed)+1 && out[len(out)-1] == '\n' {
		return out, nil
	}
	return append(bytes.Clone(trimmed), '\n'), nil
}
