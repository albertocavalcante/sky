package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/choice"
	"github.com/albertocavalcante/sky/internal/starlark/linter"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintconfig"
	"github.com/albertocavalcante/sky/internal/starlark/linter/lintrules"
)

const lintConfigStarlark = "Sky does not run Starlark configurations in the editor, so it uses the default lint rules and not those of %s. " +
	"The skylint command still runs it. To use the same rules in both, move them to a sky.toml."

// lintDrivers holds one linter for each config file in use.
type lintDrivers struct {
	*configCache[*linter.Driver]
	classifier classifier.Classifier
	host       builtins.EnvironmentProvider
	read       func(lintconfig.Source) (*linter.Config, error)
	// unrun has the message of each linter whose config has checks, until it
	// is shown.
	unrun sync.Map // *linter.Driver to string
	told  sync.Map // config path to the message last queued for it
}

func newLintDrivers(cls classifier.Classifier, host builtins.EnvironmentProvider) *lintDrivers {
	d := &lintDrivers{classifier: cls, host: host, read: func(source lintconfig.Source) (*linter.Config, error) {
		return source.Load(skyconfig.LoadStaticConfig)
	}}
	defaults, _, _ := d.build(&linter.Config{})
	d.configCache = newConfigCache(defaults, lintconfig.Find, func(source lintconfig.Source) (*linter.Driver, error) {
		config, err := d.read(source)
		if err != nil {
			return nil, err
		}
		driver, checks, err := d.build(config)
		if err == nil {
			d.noteUnrun(source.Path, driver, checks)
		}
		return driver, err
	}, lintConfigProblem)
	return d
}

// noteUnrun queues a message about the checks of a config, once until their
// number changes: a config is read again after every edit.
func (d *lintDrivers) noteUnrun(path string, driver *linter.Driver, checks int) {
	if checks == 0 {
		d.told.Delete(path)
		return
	}
	message := fmt.Sprintf("Sky does not run code of a project in the editor, so the %d check(s) of %s do not run here. Use a build of skylint with Starlark checks enabled.", checks, path)
	if before, _ := d.told.Swap(path, message); before != message {
		d.unrun.Store(driver, message)
	}
}

// lintConfigProblem tells the user why a config does not select the rules.
func lintConfigProblem(path string, err error, kept bool) string {
	switch {
	case path == "":
		return "Sky cannot choose a lint configuration and uses the default lint rules. " + err.Error()
	case errors.Is(err, skyconfig.ErrStarlarkConfig):
		return fmt.Sprintf(lintConfigStarlark, path)
	case kept:
		return fmt.Sprintf("Sky cannot use the lint configuration %s and keeps the last valid rules. %v", path, err)
	}
	return fmt.Sprintf("Sky cannot use the lint configuration %s and uses the default lint rules. %v", path, err)
}

// build returns the linter of a config and how many of its checks are on.
func (d *lintDrivers) build(config *linter.Config) (*linter.Driver, int, error) {
	registry := linter.NewRegistry()
	if err := registry.Register(lintrules.All(d.host)...); err != nil {
		return nil, 0, err
	}
	if err := registry.Register(lintrules.Policies(config.Policies, d.host)...); err != nil {
		return nil, 0, err
	}
	unrun := lintrules.Unrun(config.Checks)
	if err := registry.Register(unrun...); err != nil {
		return nil, 0, err
	}
	if err := config.ApplyToRegistry(registry); err != nil {
		return nil, 0, err
	}
	if err := registry.Validate(); err != nil {
		return nil, 0, err
	}
	enabled, err := registry.EnabledRules()
	if err != nil {
		return nil, 0, err
	}
	checks := 0
	for _, rule := range unrun {
		if slices.Contains(enabled, rule) {
			checks++
		}
	}
	return linter.NewDriverWithClassifier(registry, d.classifier), checks, nil
}

// lintDriverFor returns the linter for a document and tells the user about a
// config that cannot be used. It also brings the dialects of the document's
// directory up to date.
func (s *Server) lintDriverFor(ctx context.Context, path string) *linter.Driver {
	dir := filepath.Dir(path)
	driver, problem := s.lintDrivers.forDir(dir)
	if s.dialects != nil {
		// One message, because one file is often the cause of both problems.
		_, more := s.dialects.forDir(dir)
		problem = strings.TrimSpace(problem + "\n" + more)
	}
	if notice, ok := s.lintDrivers.unrun.LoadAndDelete(driver); ok {
		problem = strings.TrimSpace(notice.(string) + "\n" + problem)
	}
	s.showConfigProblem(ctx, problem)
	return driver
}

func (s *Server) showConfigProblem(ctx context.Context, problem string) {
	if problem == "" {
		return
	}
	s.logger.Print(problem)
	if conn := s.getConn(); conn != nil {
		const warning = 2 // LSP MessageType
		params := map[string]any{"type": warning, "message": problem}
		if err := conn.Notify(ctx, "window/showMessage", params); err != nil {
			s.logger.Printf("failed to report the configuration: %v", err)
		}
	}
}

// refreshLintConfig checks the open documents again when a watched file that
// changed can configure the linter or the dialects. It reports whether it
// rescheduled diagnostics for all open documents.
func (s *Server) refreshLintConfig(ctx context.Context, params json.RawMessage) bool {
	var p struct {
		Changes []struct {
			URI string `json:"uri"`
		} `json:"changes"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false // handleWatchedFiles reports it
	}
	for _, change := range p.Changes {
		if isLintConfigURI(change.URI) {
			s.mu.Lock()
			s.configChangedLocked(ctx)
			s.mu.Unlock()
			return true
		}
	}
	return false
}

func isLintConfigURI(uri string) bool {
	return strings.HasPrefix(uri, "file://") && isConfigOrMarker(filepath.Base(uriToPath(uri)))
}

func isConfigOrMarker(name string) bool {
	return lintconfig.IsConfigName(name) || choice.IsMarkerName(name)
}

func (s *Server) configChangedLocked(ctx context.Context) {
	s.configRevision++
	if s.dialects != nil {
		s.dialects.forget()
	}
	for _, doc := range s.documents {
		s.scheduleDiagnosticsLocked(ctx, doc)
	}
}
