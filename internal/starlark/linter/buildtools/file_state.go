package buildtools

import (
	"bytes"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/linter"
)

// fileState is what the rules know about one file. The rules of a file run one
// after another and share it, so each fact is computed once per file, and only
// if a rule asks for it. It is not safe for concurrent use.
type fileState struct {
	pristine *build.File // the shared tree, which no check may change
	content  []byte

	tree       *build.File     // see takeTree
	orig       []build.Expr    // the statements of the last tree as parsed
	features   map[string]bool // see canReport
	nonUses    map[int]bool
	natives    map[string]bool
	suppressor *linter.SuppressionParser

	directivesKnown bool
	directives      []directive
}

func newFileState(pristine *build.File, content []byte) *fileState {
	return &fileState{pristine: pristine, content: content}
}

// stats counts the adapter's expensive operations, so tests can check how much
// work a file takes without relying on wall-clock time.
var stats struct {
	checks   atomic.Int64 // checks that ran
	parses   atomic.Int64 // parses of a file for a check
	loads    atomic.Int64 // parses of a loaded file
	reads    atomic.Int64 // reads of a loaded file
	looks    atomic.Int64 // looks at a loaded file, with or without reading it
	compares atomic.Int64 // comparisons of a check's tree with the shared tree
	fixes    atomic.Int64 // fix computations (findings that share an edit list share one)
	macros   atomic.Int64 // searches for macros in the loaded files
}

// takeTree returns a private parse of the file for one check. A check that
// leaves its tree as parsed passes it on to the next check, which saves a parse
// per check.
func (s *fileState) takeTree() (*build.File, error) {
	if tree := s.tree; tree != nil {
		s.tree = nil
		return tree, nil
	}
	tree, err := parseAs(s.pristine.Type, s.pristine.Path, s.content)
	if err != nil {
		return nil, err
	}
	stats.parses.Add(1)
	s.orig = slices.Clone(tree.Stmt)
	tree.Pkg, tree.Label, tree.WorkspaceRoot = s.pristine.Pkg, s.pristine.Label, s.pristine.WorkspaceRoot
	return tree, nil
}

// returnTree keeps tree for the next check if the last check left it as parsed.
// Both trees come from the same source and no check gets the shared one, so any
// difference is an edit of the check (attr-cfg makes some).
func (s *fileState) returnTree(tree *build.File) {
	stats.compares.Add(1)
	if sameFile(tree, s.pristine) {
		s.tree = tree
	}
}

// falseUses returns nonUses of the shared tree.
func (s *fileState) falseUses() map[int]bool {
	if s.nonUses == nil {
		s.nonUses = nonUses(s.pristine)
	}
	return s.nonUses
}

// nativeRefs returns the names used as native.<name> in the file. The
// native-* fixes rewrite native.<name> to <name>, which then needs a load.
func (s *fileState) nativeRefs() map[string]bool {
	if s.natives == nil {
		s.natives = make(map[string]bool)
		build.Walk(s.pristine, func(expr build.Expr, _ []build.Expr) {
			if dot, ok := expr.(*build.DotExpr); ok {
				if x, ok := dot.X.(*build.Ident); ok && x.Name == "native" {
					s.natives[dot.Name] = true
				}
			}
		})
	}
	return s.natives
}

// directive is a node with a comment that may disable a rule for its lines.
type directive struct {
	from, to int
	comments []string // in lower case
}

// disablingComments returns the nodes with a "disable=" comment, with the extent
// of warn.DisabledWarning, which buildifier calls once per finding.
func (s *fileState) disablingComments() []directive {
	if s.directivesKnown {
		return s.directives
	}
	s.directivesKnown = true
	if !bytes.Contains(bytes.ToLower(s.content), []byte("disable=")) {
		return nil
	}
	build.Walk(s.pristine, func(expr build.Expr, _ []build.Expr) {
		comments := expr.Comment()
		var texts []string
		for _, list := range [][]build.Comment{comments.Before, comments.Suffix, comments.After} {
			for _, c := range list {
				if text := strings.ToLower(c.Token); strings.Contains(text, "disable=") {
					texts = append(texts, text)
				}
			}
		}
		if texts == nil {
			return
		}
		start, end := expr.Span()
		if len(comments.Before) > 0 {
			start, _ = comments.Before[0].Span()
		}
		if len(comments.After) > 0 {
			_, end = comments.After[len(comments.After)-1].Span()
		}
		s.directives = append(s.directives, directive{start.Line, end.Line, texts})
	})
	return s.directives
}

// fileFacts holds what the findings of one rule need to know about the file.
type fileFacts struct {
	*fileState
	rule     string
	disabled [][2]int // line ranges where a buildifier comment disables rule
}

func newFileFacts(state *fileState, rule string) *fileFacts {
	return &fileFacts{fileState: state, rule: rule, disabled: state.disabledLines(rule)}
}

// disabledLines returns the line ranges of the nodes whose comments disable
// rule, with the same matching as warn.HasDisablingComment.
func (s *fileState) disabledLines(rule string) [][2]int {
	var ranges [][2]int
	rule = strings.ToLower(rule)
	for _, d := range s.disablingComments() {
		for _, text := range d.comments {
			if disables(text, "buildifier: disable=", rule) || disables(text, "buildozer: disable=", rule) {
				ranges = append(ranges, [2]int{d.from, d.to})
				break
			}
		}
	}
	return ranges
}

// disables reports whether comment has the rule somewhere behind the directive, as
// in "disable=load, print".
func disables(comment, directive, rule string) bool {
	_, rules, found := strings.Cut(comment, directive)
	return found && strings.Contains(rules, rule)
}

func (f *fileFacts) disabledAt(line int) bool {
	for _, r := range f.disabled {
		if r[0] <= line && line <= r[1] {
			return true
		}
	}
	return false
}

// suppressedIn reports whether the rule is suppressed on any line in
// [from, to], by a buildifier comment or a skylint suppression comment.
func (f *fileFacts) suppressedIn(from, to int) bool {
	if f.suppressor == nil {
		f.suppressor = linter.NewSuppressionParserForFile(f.content, f.pristine)
	}
	for line := from; line <= to; line++ {
		if f.disabledAt(line) || f.suppressor.IsSuppressed(linter.Finding{Line: line, Rule: f.rule}) {
			return true
		}
	}
	return false
}
