package lsp

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// projectDialects classifies each file by the [dialect] table that applies to its
// directory, like skylint and skycheck, except that it never runs a Starlark config.
type projectDialects struct {
	*configCache[projectClassifier]
	names   *choice.Classifier // for documents that are not on this file system
	markers *choice.Markers
}

// projectClassifier is a classifier with the dialect files that it was made from.
type projectClassifier struct {
	*choice.Classifier
	files fileStates
}

func (c projectClassifier) readFiles() fileStates { return c.files }

var _ classifier.Classifier = projectDialects{}

// NewProjectServer is NewServerWithDialectAndLogger with the dialects that each
// project chooses in its sky.toml.
func NewProjectServer(onExit func(), provider builtins.Provider, logger *log.Logger) (*Server, error) {
	names, err := choice.New("", skyconfig.DialectConfig{}, "", nil)
	if err != nil {
		return nil, err
	}
	markers := choice.NewMarkers()
	defaults, err := choice.New("", skyconfig.DialectConfig{}, "", markers)
	if err != nil {
		return nil, err
	}
	dialects := projectDialects{names: names, markers: markers}
	dialects.configCache = newConfigCache(projectClassifier{defaults, nil}, findDialects, func(source lintconfig.Source) (projectClassifier, error) {
		return loadDialects(source, markers)
	}, dialectProblem)
	dialects.doubt = func(c projectClassifier) projectClassifier { return projectClassifier{c.Unsure(), c.files} }
	s := NewServerWithDialectAndLogger(onExit, dialects, provider, logger)
	s.dialects = &dialects
	return s, nil
}

// Classify implements classifier.Classifier. The scan of a workspace calls it for
// every file, so it looks a directory up only once.
func (p projectDialects) Classify(path string) (classifier.Classification, error) {
	if !filepath.IsAbs(path) {
		return p.names.Classify(path) // an unsaved document
	}
	return p.stored(filepath.Dir(path)).Classify(path)
}

// IsSource applies the source patterns of the target file's project to
// explicit loads, even when its dialect differs from the caller's.
func (p projectDialects) IsSource(path string) bool {
	return p.lookup(filepath.Dir(path)).value.IsSource(path)
}

// formatRule returns the engine and the kind that skyfmt uses for a document. Like
// skyfmt -w, it returns an error if there is a table that was never valid, or a dialect
// file that could never be read.
func (s *Server) formatRule(uri string) (formatter.Engine, filekind.Kind, error) {
	name := documentName(uri)
	if s.dialects == nil {
		return formatter.Default, formatter.DetectKind(name), nil
	}
	rule := func(names *choice.Classifier) (formatter.Engine, filekind.Kind, error) {
		class, engine := classify(names, name), formatter.Default
		if names.AllowsWhile(class.Dialect) {
			engine = formatter.AllowWhile(engine)
		}
		if names.TightClosing(class.Dialect) {
			engine = formatter.TightClosing(engine)
		}
		return engine, choice.FormatKind(class), nil
	}
	if !strings.HasPrefix(uri, "file://") {
		// The path is not one of this file system.
		return rule(s.dialects.names)
	}
	found := s.dialects.lookup(filepath.Dir(name))
	if input := (*inputError)(nil); errors.As(found.err, &input) && input.formats() {
		return rule(input.kinds)
	}
	// skyfmt also goes on beside a Starlark config, which it does not run.
	if found.err != nil && (!isStarlarkConfig(found.key) || errors.Is(found.err, fs.ErrNotExist)) {
		return nil, "", found.err
	}
	return rule(found.value.Classifier)
}

func isStarlarkConfig(path string) bool {
	ext := filepath.Ext(path)
	return ext == ".sky" || ext == ".star"
}

// forDir also looks for marker files again, because not every editor reports them.
func (p projectDialects) forDir(dir string) (projectClassifier, string) {
	p.markers.Forget()
	return p.configCache.forDir(dir)
}

// forget makes every document look up its config and its markers again.
func (p projectDialects) forget() {
	p.markers.Forget()
	p.configCache.forget()
}

// definedFor implements dialectDefiner.
func (p projectDialects) definedFor(path string) *dialectfile.Set {
	return p.stored(filepath.Dir(path)).Defined()
}

// SupportsDialect implements classifier.Classifier.
func (p projectDialects) SupportsDialect(dialect string) bool {
	return p.defaults.SupportsDialect(dialect)
}

// findDialects prefers sky.toml over a Starlark config in the same directory, as
// skylint does when it does not run the latter.
func findDialects(dir string) (lintconfig.Source, error) {
	paths, err := skyconfig.FindConfigs(dir)
	if err != nil || len(paths) == 0 {
		return lintconfig.Source{}, err
	}
	i := max(slices.IndexFunc(paths, choice.IsStatic), 0)
	return lintconfig.Source{Path: paths[i]}, nil
}

var errDialectsNotRead = errors.New("the dialects are in a Starlark configuration")

func loadDialects(source lintconfig.Source, markers *choice.Markers) (none projectClassifier, _ error) {
	config, err := skyconfig.LoadStaticConfig(source.Path)
	if errors.Is(err, skyconfig.ErrStarlarkConfig) {
		if choice.MentionsDialect(source.Path) {
			return none, errDialectsNotRead
		}
		names, err := choice.New("", skyconfig.DialectConfig{}, "", markers)
		return projectClassifier{Classifier: names}, err
	}
	if err != nil {
		return none, err
	}
	var paths []string
	for _, name := range config.Dialect.Definitions[:min(len(config.Dialect.Definitions), maxWatchedInputs)] {
		if local, err := filepath.Localize(name); err == nil {
			paths = append(paths, filepath.Join(filepath.Dir(source.Path), local))
		}
	}
	files := statFiles(paths)
	names, err := choice.New("", config.Dialect, source.Path, markers)
	if err != nil {
		// Like skyfmt, the formatter does not need the names of the dialects.
		kinds, _, kindsErr := choice.NewForKinds("", config.Dialect, source.Path, markers)
		if kindsErr != nil {
			kinds = nil
		}
		return none, &inputError{err, files, kinds}
	}
	return projectClassifier{names, files}, nil
}

// maxWatchedInputs is more than the dialect files that a project can have.
const maxWatchedInputs = 64

// dialectProblem tells the user why the dialects of a config do not apply.
func dialectProblem(path string, err error, kept bool) string {
	input := new(inputError)
	switch {
	case errors.Is(err, errDialectsNotRead):
		return fmt.Sprintf("Sky does not run Starlark configurations in the editor, so it does not use the dialects of %s and goes by the file names. "+
			"To use the same dialects everywhere, replace that file by a sky.toml.", path)
	case errors.Is(err, fs.ErrNotExist) && !errors.As(err, &input):
		if os.Getenv(skyconfig.EnvConfig) == "" {
			return "" // the file was removed after the search
		}
		return fmt.Sprintf("Sky cannot use the dialects of %s, the file that %s names. %v", path, skyconfig.EnvConfig, err)
	case isStarlarkConfig(path):
		return "" // there is no table that the user could miss
	case kept:
		return fmt.Sprintf("Sky cannot use the dialects of %s and keeps the last valid ones. %v", path, err)
	}
	unread := ""
	if errors.As(err, &input) && !input.formats() {
		// This comes before the error, because a long message loses its end.
		unread = " It formats no files of this project until this is fixed."
	}
	return fmt.Sprintf("Sky cannot use the dialects of %s and goes by the file names.%s %v", path, unread, err)
}
