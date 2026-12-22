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
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// projectDialects classifies each file by the [dialect] table that applies to its
// directory, like skylint and skycheck, except that it never runs a Starlark config.
type projectDialects struct {
	*configCache[*choice.Classifier]
	names   *choice.Classifier // for documents that are not on this file system
	markers *choice.Markers
}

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
	dialects.configCache = newConfigCache(defaults, findDialects, func(source lintconfig.Source) (*choice.Classifier, error) {
		return loadDialects(source, markers)
	}, dialectProblem)
	dialects.doubt = (*choice.Classifier).Unsure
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

// formatKind returns the kind that skyfmt gives a document. Like skyfmt, it returns an
// error if there is a table that was never valid.
func (s *Server) formatKind(uri string) (filekind.Kind, error) {
	name := documentName(uri)
	if s.dialects == nil {
		return formatter.DetectKind(name), nil
	}
	if !strings.HasPrefix(uri, "file://") {
		// The path is not one of this file system.
		return choice.FormatKind(classify(s.dialects.names, name)), nil
	}
	found := s.dialects.lookup(filepath.Dir(name))
	// skyfmt also goes on beside a Starlark config, which it does not run.
	if found.err != nil && (!isStarlarkConfig(found.key) || errors.Is(found.err, fs.ErrNotExist)) {
		return "", found.err
	}
	return choice.FormatKind(classify(found.value, name)), nil
}

func isStarlarkConfig(path string) bool {
	ext := filepath.Ext(path)
	return ext == ".sky" || ext == ".star"
}

// forDir also looks for marker files again, because not every editor reports them.
func (p projectDialects) forDir(dir string) (*choice.Classifier, string) {
	p.markers.Forget()
	return p.configCache.forDir(dir)
}

// forget makes every document look up its config and its markers again.
func (p projectDialects) forget() {
	p.markers.Forget()
	p.configCache.forget()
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

func loadDialects(source lintconfig.Source, markers *choice.Markers) (*choice.Classifier, error) {
	config, err := skyconfig.LoadStaticConfig(source.Path)
	if errors.Is(err, skyconfig.ErrStarlarkConfig) {
		if choice.MentionsDialect(source.Path) {
			return nil, errDialectsNotRead
		}
		return choice.New("", skyconfig.DialectConfig{}, "", markers)
	}
	if err != nil {
		return nil, err
	}
	return choice.New("", config.Dialect, source.Path, markers)
}

// dialectProblem tells the user why the dialects of a config do not apply.
func dialectProblem(path string, err error, kept bool) string {
	switch {
	case errors.Is(err, errDialectsNotRead):
		return fmt.Sprintf("Sky does not run Starlark configurations in the editor, so it does not use the dialects of %s and goes by the file names. "+
			"To use the same dialects everywhere, replace that file by a sky.toml.", path)
	case errors.Is(err, fs.ErrNotExist):
		if os.Getenv(skyconfig.EnvConfig) == "" {
			return "" // the file was removed after the search
		}
		return fmt.Sprintf("Sky cannot use the dialects of %s, the file that %s names. %v", path, skyconfig.EnvConfig, err)
	case isStarlarkConfig(path):
		return "" // there is no table that the user could miss
	case kept:
		return fmt.Sprintf("Sky cannot use the dialects of %s and keeps the last valid ones. %v", path, err)
	}
	return fmt.Sprintf("Sky cannot use the dialects of %s and goes by the file names. %v", path, err)
}
