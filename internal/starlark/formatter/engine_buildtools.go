package formatter

import (
	"bytes"
	"fmt"
	"maps"
	"slices"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
	"github.com/albertocavalcante/sky/internal/starlark/printer"
)

// Buildtools is the upstream bazel-contrib/buildtools-based formatter. It is
// the current default and the stable baseline that every other engine is
// compared against during migration.
var Buildtools Engine = buildtoolsEngine{}

type buildtoolsEngine struct{}

var byteOrderMark = []byte("\ufeff")

func (buildtoolsEngine) Name() string { return "buildtools" }

func (e buildtoolsEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
	// Upstream would move a byte order mark with the first statement.
	if rest, ok := bytes.CutPrefix(src, byteOrderMark); ok {
		out, err := e.Format(rest, path, kind)
		if err != nil {
			return nil, err
		}
		return slices.Concat(byteOrderMark, out), nil
	}
	if err := validateSource(src, path); err != nil {
		return nil, err
	}
	f, err := parse(src, path, kind)
	if err != nil {
		// Leave the source untouched. Buildtools does not count tabs as
		// indentation; explain the limitation when a parse failure occurs in
		// a file containing leading tabs.
		if hasTabIndentation(src) {
			return nil, fmt.Errorf("parsing %s: buildtools may reject tab indentation (use spaces): %w", path, err)
		}
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	out, err := formatChecked(src, f, path, kind)
	if err == nil || !bytes.ContainsRune(src, '#') || !bytes.Contains(src, []byte("else")) {
		return out, err
	}
	// The default way cannot format every file with a commented conditional.
	conservative, conservativeErr := formatConservatively(src, path, kind, func(src []byte) ([]byte, error) {
		f, err := parse(src, path, kind)
		if err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
		return formatChecked(src, f, path, kind)
	})
	if conservativeErr != nil {
		return nil, err // it names the line
	}
	return conservative, nil
}

// formatChecked formats f, the tree of src, until the result is stable, and
// checks it.
func formatChecked(src []byte, f *build.File, path string, kind filekind.Kind) ([]byte, error) {
	out, err := formatBuildtoolsTree(src, f, path, kind)
	if err != nil {
		return nil, err
	}
	return checkedOutput(src, out, path, kind, func(out []byte) ([]byte, error) {
		f, err := parse(out, path, kind)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
		}
		return formatBuildtoolsTree(out, f, path, kind)
	})
}

// formatBuildtoolsTree formats f, the tree of src, once.
func formatBuildtoolsTree(src []byte, f *build.File, path string, kind filekind.Kind) ([]byte, error) {
	if hasCommentedConditional(src, f) {
		return keepConditionalComments(src, f, path, kind)
	}
	rewriteBuildtoolsTree(f, kind)
	return printer.FormatWithoutRewriting(f), nil
}

// checkedOutput returns the final result for src if it is stable and keeps the
// comments and the operands of not. out is the first result, and format formats
// a result again.
func checkedOutput(src, out []byte, path string, kind filekind.Kind, format func([]byte) ([]byte, error)) ([]byte, error) {
	if sameLines(src, out) {
		return out, nil
	}
	out, err := stableOutput(out, path, format)
	if err != nil {
		return nil, err
	}
	if err := verifyComments(src, out, path); err != nil {
		return nil, err
	}
	if loadsFirst(kind) {
		if err := verifyNotBindings(src, out, path); err != nil {
			return nil, err
		}
		if !sortsArguments(kind) {
			err = verifyCallArgumentOrder(src, out, path)
		}
	} else {
		err = verifyProgram(src, out, path, kind)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// loadsFirst reports whether the file is Bazel's or Buck2's. These load all files
// before they run the first statement, so the order of loads does not matter. In
// Buck2, that is DiceCalculationDelegate::prepare_eval. Only WORKSPACE files run
// in parts, and in them upstream does not move loads to the top.
func loadsFirst(kind filekind.Kind) bool { return kind.IsBazel() || kind.IsBuck() }

// sameLines reports whether out is src, or src with other line endings. Such a
// result needs no further check: it is the text that was parsed.
func sameLines(src, out []byte) bool {
	if len(src) == len(out) {
		return bytes.Equal(src, out)
	}
	return len(src) > len(out) && bytes.Equal(bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n")), out)
}

// stableOutput formats out, the first result, until that changes nothing.
// The upstream printer can place a comment or a blank line where its parser
// reads it differently, and then a second run would change the file again.
//
// format must reject invalid syntax, because the printer can emit it.
func stableOutput(out []byte, path string, format func([]byte) ([]byte, error)) ([]byte, error) {
	const maxPasses = 4
	for range maxPasses {
		next, err := format(out)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(out, next) {
			return out, nil
		}
		out = next
	}
	return nil, fmt.Errorf("%w: %s: formatting does not settle", ErrInvalidFormattedOutput, path)
}

// verifyComments checks that out has the comments of src. Their order is not
// compared, because the rewrites sort the code they belong to.
func verifyComments(src, out []byte, path string) error {
	if !bytes.ContainsRune(src, '#') {
		return nil
	}
	before, _ := commentPlaces(src)
	after, _ := commentPlaces(out)
	if !maps.Equal(commentCounts(before), commentCounts(after)) {
		return fmt.Errorf("%w: %s: formatting loses or joins comments", ErrInvalidFormattedOutput, path)
	}
	return nil
}

// rewriteBuildtoolsTree applies the dialect-specific rewrites. After it, f is
// only good for [printer.FormatWithoutRewriting].
func rewriteBuildtoolsTree(f *build.File, kind filekind.Kind) {
	if !loadsFirst(kind) {
		printer.RewriteLayout(f)
		return
	}
	if !kind.IsBuck() {
		printer.Rewrite(f)
		return
	}
	// Use generic Starlark rewrites with the layout of the file type.
	// Bazel-only label shortening, argument/list ordering and other
	// BUILD rewrites are not valid assumptions for Buck2 rules, nor is
	// the sorting of the lists given to visibility() in .bzl files.
	originalType := f.Type
	f.Type = build.TypeDefault
	printer.Rewrite(f)
	f.Type = originalType
}

// parse parses source code using the appropriate buildtools parser based
// on file kind. Lives on the buildtools engine because it's
// buildtools-specific; other engines bring their own parsers.
func parse(src []byte, path string, kind filekind.Kind) (*build.File, error) {
	parse := buildtoolsParser(kind)
	file, err := parse(path, src)
	return file, parsecompat.DiagnoseFStrings(path, src, err, parse)
}

func buildtoolsParser(kind filekind.Kind) func(string, []byte) (*build.File, error) {
	switch kind {
	case filekind.KindBUILD, filekind.KindBUCK:
		return parsecompat.Parser(build.TypeBuild)
	case filekind.KindWORKSPACE:
		return parsecompat.Parser(build.TypeWorkspace)
	case filekind.KindMODULE:
		return parsecompat.Parser(build.TypeModule)
	case filekind.KindBzl, filekind.KindBzlmod, filekind.KindBzlBuck:
		return parsecompat.Parser(build.TypeBzl)
	default:
		// KindStarlark, KindSkyI, KindUnknown, or any other.
		return func(path string, src []byte) (*build.File, error) {
			file, err := parsecompat.Parse(build.TypeDefault, path, src)
			return file, parsecompat.Diagnose(path, src, err)
		}
	}
}
