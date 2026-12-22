package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
// the server, and skyconfig limits how deeply TOML is nested.
const maxLintConfigBytes = 16 << 10

// maxLintConfigProblem bounds the error text shown to the user, in runes.
const maxLintConfigProblem = 500

const lintConfigStarlark = "Sky does not run Starlark configurations in the editor, so it uses the default lint rules and not those of %s. " +
	"The skylint command still runs it. To use the same rules in both, move them to a .skylint.json file."

// lintDrivers holds one linter for each config file in use.
type lintDrivers struct {
	classifier classifier.Classifier
	defaults   *linter.Driver
	read       func(lintconfig.Source) (*linter.Config, error)

	mu       sync.Mutex                 // not held while a config is read
	files    map[string]*lintConfigFile // by config path
	selected map[string]string          // the config path last found, by directory
	problems map[string]string          // the current problem, by config path or directory
}

type lintConfigFile struct {
	mu     sync.Mutex
	info   os.FileInfo    // identifies the content that was read last
	driver *linter.Driver // from the last valid content, nil without one
}

func newLintDrivers(cls classifier.Classifier) *lintDrivers {
	d := &lintDrivers{
		classifier: cls,
		read: func(source lintconfig.Source) (*linter.Config, error) {
			return source.Load(skyconfig.LoadStaticConfig)
		},
		files: make(map[string]*lintConfigFile), selected: make(map[string]string), problems: make(map[string]string),
	}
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
	if err != nil {
		return d.defaults, d.note(dir, "Sky cannot choose a lint configuration and uses the default lint rules. "+err.Error())
	}
	file := d.selectFile(dir, source.Path)
	if file == nil {
		return d.defaults, ""
	}
	file.mu.Lock()
	defer file.mu.Unlock()
	info, err := os.Stat(source.Path)
	if err != nil || !sameFileState(file.info, info) {
		file.info = info
		driver, err = d.load(source, info, err)
		switch {
		case err == nil:
			file.driver = driver
			d.resolve(source.Path)
		case errors.Is(err, skyconfig.ErrStarlarkConfig):
			problem = d.note(source.Path, fmt.Sprintf(lintConfigStarlark, source.Path))
		default:
			rules := "keeps the last valid rules"
			if file.driver == nil {
				rules = "uses the default lint rules"
			}
			problem = d.note(source.Path, fmt.Sprintf("Sky cannot use the lint configuration %s and %s. %v", source.Path, rules, err))
		}
	}
	if file.driver == nil {
		return d.defaults, problem
	}
	return file.driver, problem
}

// selectFile records which config dir uses and returns its entry, or nil for no
// config. A config that was used before and is gone is forgotten.
func (d *lintDrivers) selectFile(dir, path string) *lintConfigFile {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resolveLocked(dir)
	if old := d.selected[dir]; old != path {
		if _, err := os.Stat(old); old != "" && errors.Is(err, os.ErrNotExist) {
			delete(d.files, old)
			d.resolveLocked(old)
		}
		d.selected[dir] = path
	}
	if path == "" {
		return nil
	}
	if d.files[path] == nil {
		d.files[path] = &lintConfigFile{}
	}
	return d.files[path]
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
	config, err := d.read(source)
	if err != nil {
		return nil, err
	}
	return d.build(config)
}

// note records a problem and returns it unless it is already known, also from
// another directory.
func (d *lintDrivers) note(key, problem string) string {
	if r := []rune(problem); len(r) > maxLintConfigProblem {
		problem = string(r[:maxLintConfigProblem]) + "..."
	}
	d.mu.Lock()
	defer d.mu.Unlock()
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

// resolve forgets the problem of key, also where other directories share it, so
// that it is told again if it comes back.
func (d *lintDrivers) resolve(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resolveLocked(key)
}

func (d *lintDrivers) resolveLocked(key string) {
	if problem, ok := d.problems[key]; ok {
		maps.DeleteFunc(d.problems, func(_, other string) bool { return other == problem })
	}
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
