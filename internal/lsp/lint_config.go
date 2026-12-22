package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/buildtools"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
)

// A config comes with the source tree, so an editor reads it before anyone has
// looked at it. It can only select rules, and a Starlark config is not run. The
// size limit and the check for a regular file keep a hostile one from blocking
// the server.
const maxLintConfigBytes = 1 << 20

// maxLintConfigProblem bounds the error text shown to the user, in runes.
const maxLintConfigProblem = 500

const (
	lintConfigUnusable = "Sky cannot use the lint configuration and keeps the previous rules. "
	lintConfigStarlark = "Sky does not run Starlark configurations in the editor, so it uses the default lint rules and not those of %s. " +
		"The skylint command still runs it. To use the same rules in both, move them to a .skylint.json file."
)

// lintDrivers holds one linter for each config file in use.
type lintDrivers struct {
	classifier classifier.Classifier

	mu       sync.Mutex
	defaults *linter.Driver
	files    map[string]lintConfigFile // by config path
	problems map[string]string         // last problem by config path or directory
}

type lintConfigFile struct {
	info   os.FileInfo // identifies the content that driver was built from
	driver *linter.Driver
}

func newLintDrivers(cls classifier.Classifier) *lintDrivers {
	d := &lintDrivers{classifier: cls, files: make(map[string]lintConfigFile), problems: make(map[string]string)}
	d.defaults, _ = d.build(&linter.Config{})
	return d
}

func (d *lintDrivers) build(config *linter.Config) (*linter.Driver, error) {
	registry := linter.NewRegistry()
	if err := registry.Register(buildtools.AllRules()...); err != nil {
		return nil, err
	}
	if err := config.ApplyToRegistry(registry); err != nil {
		return nil, err
	}
	if err := registry.Validate(); err != nil {
		return nil, err
	}
	return linter.NewDriverWithClassifier(registry, d.classifier), nil
}

// forDir returns the linter that `skylint` would use when run in dir, or the
// default one if that takes a Starlark config, which skyls does not run. The
// config is looked up on every call, which costs a few stat calls, and read
// again only when it changed. While it is invalid, its last valid rules apply,
// or else the default ones. A problem is returned the first time it is seen.
func (d *lintDrivers) forDir(dir string) (driver *linter.Driver, problem string) {
	if !filepath.IsAbs(dir) {
		return d.defaults, "" // an unsaved document
	}
	source, err := lintconfig.Find(dir)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		return d.defaults, d.noteLocked(dir, lintConfigUnusable+err.Error())
	}
	delete(d.problems, dir)
	if source.Path == "" {
		return d.defaults, ""
	}
	info, err := os.Stat(source.Path)
	file, known := d.files[source.Path]
	if err == nil && known && sameFileState(file.info, info) {
		return file.driver, ""
	}
	if !known {
		file.driver = d.defaults
	}
	file.info = info
	loaded, err := d.load(source, info, err)
	if err == nil {
		file.driver = loaded
		delete(d.problems, source.Path)
	} else if errors.Is(err, skyconfig.ErrStarlarkConfig) {
		problem = d.noteLocked(source.Path, fmt.Sprintf(lintConfigStarlark, source.Path))
	} else {
		problem = d.noteLocked(source.Path, lintConfigUnusable+source.Path+": "+err.Error())
	}
	d.files[source.Path] = file
	return file.driver, problem
}

func (d *lintDrivers) load(source lintconfig.Source, info os.FileInfo, err error) (*linter.Driver, error) {
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("not a regular file")
	case info.Size() > maxLintConfigBytes:
		return nil, fmt.Errorf("too large (limit %d bytes)", maxLintConfigBytes)
	}
	config, err := source.Load(skyconfig.LoadStaticConfig)
	if err != nil {
		return nil, err
	}
	return d.build(config)
}

// noteLocked records a problem and returns it unless it is already known, also
// from another directory.
func (d *lintDrivers) noteLocked(key, problem string) string {
	if r := []rune(problem); len(r) > maxLintConfigProblem {
		problem = string(r[:maxLintConfigProblem]) + "..."
	}
	known := false
	for _, other := range d.problems {
		known = known || other == problem
	}
	d.problems[key] = problem
	if known {
		return ""
	}
	return problem
}

func sameFileState(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// lintDriverFor returns the linter for a document and tells the user about a
// config that cannot be used.
func (s *Server) lintDriverFor(ctx context.Context, path string) *linter.Driver {
	driver, problem := s.lintDrivers.forDir(filepath.Dir(path))
	if problem == "" {
		return driver
	}
	s.logger.Print(problem)
	if conn := s.getConn(); conn != nil {
		const warning = 2 // LSP MessageType
		params := map[string]any{"type": warning, "message": problem}
		if err := conn.Notify(ctx, "window/showMessage", params); err != nil {
			s.logger.Printf("failed to report the lint configuration: %v", err)
		}
	}
	return driver
}

// refreshLintConfig checks the open documents again when a watched file that
// changed can configure the linter.
func (s *Server) refreshLintConfig(ctx context.Context, params json.RawMessage) {
	var p struct {
		Changes []struct {
			URI string `json:"uri"`
		} `json:"changes"`
	}
	if json.Unmarshal(params, &p) != nil {
		return // handleWatchedFiles reports it
	}
	for _, change := range p.Changes {
		if isLintConfigURI(change.URI) {
			s.mu.Lock()
			s.scheduleAllDiagnosticsLocked(ctx)
			s.mu.Unlock()
			return
		}
	}
}

func isLintConfigURI(uri string) bool {
	return strings.HasPrefix(uri, "file://") && lintconfig.IsConfigName(filepath.Base(uriToPath(uri)))
}

func (s *Server) scheduleAllDiagnosticsLocked(ctx context.Context) {
	for _, doc := range s.documents {
		s.scheduleDiagnosticsLocked(ctx, doc)
	}
}
