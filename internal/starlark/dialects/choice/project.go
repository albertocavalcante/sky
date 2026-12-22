package choice

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Project is the [dialect] table of a project, read without running any code.
type Project struct {
	Table skyconfig.DialectConfig
	Path  string // the file that holds the table, or ""
	// Ignored is a Starlark config that seems to choose dialects, or "". Its table
	// is not used, because only running the file would tell what it is.
	Ignored string
}

// FindProject reads the table from the sky.toml that applies to dir. Only a TOML
// config that is not valid is an error.
func FindProject(dir string) (Project, error) {
	var project Project
	paths, err := skyconfig.FindConfigs(dir)
	if err != nil {
		return project, err
	}
	for _, path := range paths {
		if !IsStatic(path) {
			if MentionsDialect(path) {
				project.Ignored = path
			}
			continue
		}
		if info, err := os.Stat(path); os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
			continue // it holds no table: a wrong SKY_CONFIG, for example
		}
		config, err := skyconfig.LoadStaticConfig(path)
		if err != nil {
			return project, err
		}
		project.Table, project.Path = config.Dialect, path
	}
	return project, nil
}

// IsStatic reports whether a config file can be read without running it.
func IsStatic(path string) bool { return filepath.Ext(path) == ".toml" }

// MentionsDialect reports whether a Starlark config seems to choose dialects. It
// cannot load other files, so the key is in its text.
func MentionsDialect(path string) bool {
	text, err := filekind.ReadConfigFile(path)
	return err == nil && bytes.Contains(text, []byte("dialect"))
}

// FormatKind returns the kind that selects how a file is formatted. The formatter
// takes no dialect, and Buck2 has kinds of its own.
func FormatKind(class classifier.Classification) filekind.Kind {
	if class.Dialect == buck2 {
		switch class.FileKind {
		case filekind.KindBUILD:
			return filekind.KindBUCK
		case filekind.KindBzl:
			return filekind.KindBzlBuck
		}
	}
	return class.FileKind
}
