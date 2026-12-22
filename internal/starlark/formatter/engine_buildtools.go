package formatter

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/albertocavalcante/starlark-cst-go/lexer"
	"github.com/albertocavalcante/starlark-cst-go/syntax"
	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/printer"
)

// Buildtools is the upstream bazelbuild/buildtools-based formatter. It is
// the current default and the stable baseline that every other engine is
// compared against during migration.
var Buildtools Engine = buildtoolsEngine{}

type buildtoolsEngine struct{}

func (buildtoolsEngine) Name() string { return "buildtools" }

func (buildtoolsEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	if err := validateSource(src, path); err != nil {
		return nil, err
	}
	f, err := parse(src, path, kind)
	if err != nil {
		// Leave the source untouched. Buildtools does not count tabs as
		// indentation; explain the limitation when a parse failure occurs in
		// a file containing leading tabs.
		for line := range bytes.SplitSeq(src, []byte("\n")) {
			leading := line[:len(line)-len(bytes.TrimLeft(line, " \t"))]
			if bytes.ContainsRune(leading, '\t') {
				return nil, fmt.Errorf("parsing %s: buildtools may reject tab indentation (use spaces): %w", path, err)
			}
		}
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if bytes.ContainsRune(src, '#') && bytes.Contains(src, []byte("else")) && hasCommentedConditional(f) {
		return formatCommentedConditional(src, path, kind, f)
	}
	out, err := stableOutput(src, formatBuildtoolsTree(f, kind), path, kind)
	if err != nil {
		return nil, err
	}
	if err := verifyNotBindings(src, out, path); err != nil {
		return nil, err
	}
	return out, nil
}

// stableOutput formats out, the first result for src, until that changes nothing.
// The upstream printer can place a comment or a blank line where its parser
// reads it differently, and then a second run would change the file again.
//
// It also validates the output: the printer can emit invalid syntax, for
// example a trailing comma in an unparenthesized tuple subscript.
func stableOutput(src, out []byte, path string, kind filekind.Kind) ([]byte, error) {
	if bytes.Equal(src, out) {
		return out, nil
	}
	const maxPasses = 4
	for range maxPasses {
		f, err := parse(out, path, kind)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
		}
		next := formatBuildtoolsTree(f, kind)
		if bytes.Equal(out, next) {
			return out, nil
		}
		out = next
	}
	return nil, fmt.Errorf("%w: %s: formatting does not settle", ErrInvalidFormattedOutput, path)
}

// formatBuildtoolsTree applies the ordinary dialect-specific printer without
// re-entering the conditional fallback.
func formatBuildtoolsTree(f *build.File, kind filekind.Kind) []byte {
	if kind == filekind.KindBUCK {
		// Use generic Starlark rewrites with the BUILD printer layout.
		// Bazel-only label shortening, argument/list ordering and other
		// BUILD rewrites are not valid assumptions for Buck2 rules.
		originalType := f.Type
		f.Type = build.TypeDefault
		printer.Rewrite(f)
		f.Type = originalType
		return printer.FormatWithoutRewriting(f)
	}
	return printer.Format(f)
}

// Buildtools prints a conditional on one line, even when its operands
// have their own comments. Preserve multiline conditionals through the
// trivia-aware engine in this case.
func hasCommentedConditional(file *build.File) bool {
	found := false
	build.Walk(file, func(node build.Expr, _ []build.Expr) {
		if found {
			return
		}
		conditional, ok := node.(*build.ConditionalExpr)
		if !ok {
			return
		}
		found = isCommentedMultiline(conditional)
	})
	return found
}

func isCommentedMultiline(conditional *build.ConditionalExpr) bool {
	start, end := conditional.Span()
	if start.Line == end.Line {
		return false
	}
	commented := false
	build.Walk(conditional, func(child build.Expr, _ []build.Expr) {
		comments := child.Comment()
		commented = commented || len(comments.Before)+len(comments.Suffix)+len(comments.After) > 0
	})
	return commented
}

func formatCommentedConditional(src []byte, path string, kind filekind.Kind, original *build.File) ([]byte, error) {
	out, err := CST.Format(src, path, kind)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(src, out) {
		return out, nil
	}
	formatted, err := parse(out, path, kind)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	if !hasCommentedConditional(formatted) {
		return nil, fmt.Errorf("%w: %s: conditional comment layout changed", ErrInvalidFormattedOutput, path)
	}
	// Prove that each protected conditional retains its tokens and comment
	// ownership, while allowing ordinary formatter rewrites elsewhere.
	if !preservesConditionalTrivia(src, out, original, formatted, kind) {
		return nil, fmt.Errorf("%w: %s: cannot preserve conditional comments", ErrInvalidFormattedOutput, path)
	}
	// Confirm the second default-engine pass would select the same path
	// and return the same bytes.
	again, err := CST.Format(out, path, kind)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(out, again) {
		return nil, fmt.Errorf("%w: %s: conditional comment formatting is unstable", ErrInvalidFormattedOutput, path)
	}
	return out, nil
}

// conditionalTokens also records trivia on the first token after the
// expression: the lexer can attach an end-of-line comment there.
type conditionalTokens struct {
	tokens    []lexer.Token
	following []syntax.Trivia
}

func preservesConditionalTrivia(src, out []byte, beforeFile, afterFile *build.File, kind filekind.Kind) bool {
	before, beforeDiagnostics := lexer.Lex(src)
	after, afterDiagnostics := lexer.Lex(out)
	if len(beforeDiagnostics) != 0 || len(afterDiagnostics) != 0 || !maps.Equal(commentCounts(before), commentCounts(after)) {
		return false
	}
	a, ok := protectedConditionals(beforeFile, before)
	if !ok {
		return false
	}
	b, ok := protectedConditionals(afterFile, after)
	if !ok || len(a) == 0 || !slices.EqualFunc(a, b, func(x, y conditionalTokens) bool {
		return slices.EqualFunc(x.tokens, y.tokens, equalTokenAndTrivia) && slices.Equal(x.following, y.following)
	}) {
		return false
	}
	// Normalizing both parsed files also detects changes outside the protected
	// conditional, while accepting rewrites made by the ordinary formatter.
	// It mutates the trees, so do this only after extracting source spans.
	return bytes.Equal(formatBuildtoolsTree(beforeFile, kind), formatBuildtoolsTree(afterFile, kind))
}

func commentCounts(tokens []lexer.Token) map[string]int {
	counts := make(map[string]int)
	for _, token := range tokens {
		for _, list := range [][]syntax.Trivia{token.Leading, token.Trailing} {
			for _, trivia := range list {
				if trivia.Kind() == syntax.TriviaComment {
					counts[trivia.Text()]++
				}
			}
		}
	}
	return counts
}

func protectedConditionals(file *build.File, tokens []lexer.Token) ([]conditionalTokens, bool) {
	var result []conditionalTokens
	valid := true
	build.Walk(file, func(node build.Expr, _ []build.Expr) {
		conditional, ok := node.(*build.ConditionalExpr)
		if !ok {
			return
		}
		if !isCommentedMultiline(conditional) {
			return
		}
		start, end := conditional.Span()
		var group conditionalTokens
		for _, token := range tokens {
			if token.Span.Start >= start.Byte && token.Span.Start < end.Byte {
				group.tokens = append(group.tokens, token)
			} else if token.Span.Start >= end.Byte {
				group.following = meaningfulTrivia(token.Leading)
				break
			}
		}
		if len(group.tokens) == 0 {
			valid = false
		}
		result = append(result, group)
	})
	return result, valid
}

func equalTokenAndTrivia(a, b lexer.Token) bool {
	return a.Kind == b.Kind && a.Text == b.Text &&
		slices.Equal(meaningfulTrivia(a.Leading), meaningfulTrivia(b.Leading)) &&
		slices.Equal(meaningfulTrivia(a.Trailing), meaningfulTrivia(b.Trailing))
}

func meaningfulTrivia(trivia []syntax.Trivia) []syntax.Trivia {
	// The lexer may own an end-of-line comment as leading trivia of the
	// following token. Keep its newline boundaries to distinguish that
	// comment from a standalone comment before the same token.
	hasComment := slices.ContainsFunc(trivia, func(item syntax.Trivia) bool {
		return item.Kind() == syntax.TriviaComment
	})
	var retained []syntax.Trivia
	for _, item := range trivia {
		switch item.Kind() {
		case syntax.TriviaWhitespace:
			continue
		case syntax.TriviaNewline:
			if !hasComment {
				continue
			}
			item = syntax.NewTrivia(item.Kind(), strings.ReplaceAll(item.Text(), "\r\n", "\n"))
		}
		retained = append(retained, item)
	}
	return retained
}

// parse parses source code using the appropriate buildtools parser based
// on file kind. Lives on the buildtools engine because it's
// buildtools-specific; other engines bring their own parsers.
func parse(src []byte, path string, kind filekind.Kind) (*build.File, error) {
	switch kind {
	case filekind.KindBUILD, filekind.KindBUCK:
		return build.ParseBuild(path, src)
	case filekind.KindWORKSPACE:
		return build.ParseWorkspace(path, src)
	case filekind.KindMODULE:
		return build.ParseModule(path, src)
	case filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck:
		return build.ParseBzl(path, src)
	default:
		// KindStarlark, KindSkyI, KindUnknown, or any other.
		file, err := build.ParseDefault(path, src)
		return file, parsecompat.Diagnose(path, src, err)
	}
}
