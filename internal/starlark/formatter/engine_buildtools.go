package formatter

import (
	"bytes"
	"fmt"

	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/parsecompat"
)

// Buildtools is the upstream bazelbuild/buildtools-based formatter. It is
// the current default and the stable baseline that every other engine is
// compared against during migration.
var Buildtools Engine = buildtoolsEngine{}

type buildtoolsEngine struct{}

func (buildtoolsEngine) Name() string { return "buildtools" }

func (buildtoolsEngine) Format(src []byte, path string, kind filekind.Kind) ([]byte, error) {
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
	var out []byte
	if kind == filekind.KindBUCK {
		// Use generic Starlark rewrites with the BUILD printer layout.
		// Bazel-only label shortening, argument/list ordering and other
		// BUILD rewrites are not valid assumptions for Buck2 rules.
		originalType := f.Type
		f.Type = build.TypeDefault
		build.Rewrite(f)
		f.Type = originalType
		out = build.FormatWithoutRewriting(f)
	} else {
		out = build.Format(f)
	}
	// The upstream printer can emit invalid syntax (for example, a trailing
	// comma in an unparenthesized tuple subscript). Validate every result
	// before callers can write it to disk.
	if _, err := parse(out, path, kind); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidFormattedOutput, path, err)
	}
	if err := verifyComparisonBindings(src, out, path); err != nil {
		return nil, err
	}
	return out, nil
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
