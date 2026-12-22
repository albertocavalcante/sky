package choice

import (
	"bytes"
	"errors"
	"fmt"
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
	// Unread says why the file that SKY_CONFIG names cannot hold a table, or is nil.
	Unread error
}

// FindProject reads the table from the sky.toml that applies to dir. Only a TOML
// config that is not valid is an error.
func FindProject(dir string) (Project, error) {
	var project Project
	paths, err := skyconfig.FindConfigs(dir)
	if err != nil {
		return project, err
	}
	named := os.Getenv(skyconfig.EnvConfig) != ""
	for _, path := range paths {
		if named {
			if project.Unread = checkNamed(path); project.Unread != nil {
				return project, nil
			}
		}
		if !IsStatic(path) {
			if MentionsDialect(path) {
				project.Ignored = path
			}
			continue
		}
		if info, err := os.Stat(path); os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
			continue // it holds no table
		}
		config, err := skyconfig.LoadStaticConfig(path)
		if err != nil {
			return project, err
		}
		project.Table, project.Path = config.Dialect, path
	}
	return project, nil
}

// checkNamed returns an error unless path is a file of a known format.
func checkNamed(path string) error {
	info, err := os.Stat(path)
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s: not a regular file", path)
	}
	if err == nil && !IsStatic(path) {
		if _, err = skyconfig.LoadStaticConfig(path); errors.Is(err, skyconfig.ErrStarlarkConfig) {
			err = nil
		} else {
			err = fmt.Errorf("%s: %w", path, err)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", skyconfig.EnvConfig, err)
	}
	return nil
}

// IsStatic reports whether a config file can be read without running it.
func IsStatic(path string) bool { return filepath.Ext(path) == ".toml" }

// MentionsDialect reports whether a Starlark config seems to choose dialects. It
// cannot load other files, so the key is in its text.
func MentionsDialect(path string) bool {
	text, err := filekind.ReadConfigFile(path)
	return err == nil && bytes.Contains(text, []byte("dialect"))
}

// TypeKind returns the kind that selects how a file is formatted if the user says its
// kind and, unless it is "", its dialect.
func TypeKind(dialect string, kind filekind.Kind) filekind.Kind {
	if dialect == "" || kind != filekind.KindBUILD && kind != filekind.KindBzl {
		return kind
	}
	return FormatKind(chosen(dialect, "", kind, ""))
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
