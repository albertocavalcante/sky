// Package choice decides the dialect of each file. A name that only one host uses
// settles it. For any other file the first answer wins: the --dialect flag, a path
// rule of the [dialect] table in the project configuration, its default, the nearest
// marker file such as .buckconfig, and last the file name.
package choice

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const (
	bazel    = "bazel"
	buck2    = "buck2"
	starlark = "starlark"
)

// Names returns the dialects a user can choose.
func Names() []string { return []string{bazel, buck2, starlark} }

// FlagHelp describes the --dialect flag of every tool.
const FlagHelp = "`dialect` of files whose name does not settle it, such as .bzl: bazel, buck2 or starlark (default: the [dialect] config, then the nearest .buckconfig or MODULE.bazel, then the file name)"

// CheckName returns an error that lists the valid names unless name is one.
func CheckName(name string) error {
	if slices.Contains(Names(), name) {
		return nil
	}
	return fmt.Errorf("unknown dialect %q (expected %s)", name, strings.Join(Names(), ", "))
}

// Classifier classifies files by name and by the choices of the user.
type Classifier struct {
	names    classifier.Classifier
	flag     string
	rules    []rule
	fallback string
	config   string // the config file, or ""
	root     string // the directory that rules are relative to
	markers  *Markers
	unsure   bool // a table exists that could not be used
}

var _ classifier.Classifier = (*Classifier)(nil)

type rule struct {
	patterns []pattern
	dialect  string
}

// New returns the classifier for a value of --dialect, or "", and the [dialect]
// table of the config file at configPath. Nil markers are for paths that are not on
// this file system. Without all of them it classifies like
// classifier.DefaultClassifier. It returns an error for a table that is not valid,
// also when the flag makes it irrelevant.
func New(flag string, table skyconfig.DialectConfig, configPath string, markers *Markers) (*Classifier, error) {
	c := &Classifier{names: classifier.NewDefaultClassifier(), flag: flag, fallback: table.Default, config: configPath, markers: markers}
	if flag != "" {
		if err := CheckName(flag); err != nil {
			return nil, err
		}
	}
	var err error
	if c.rules, err = parseTable(table); err != nil {
		return nil, fmt.Errorf("config %s: %w", configPath, err)
	}
	if len(c.rules) > 0 {
		if c.root, err = filepath.Abs(filepath.Dir(configPath)); err != nil {
			return nil, fmt.Errorf("config %s: %w", configPath, err)
		}
	}
	return c, nil
}

// parseTable checks the table and returns its rules.
func parseTable(table skyconfig.DialectConfig) ([]rule, error) {
	if table.Default != "" {
		if err := CheckName(table.Default); err != nil {
			return nil, fmt.Errorf("dialect.default: %w", err)
		}
	}
	var rules []rule
	for i, r := range table.Rules {
		if err := CheckName(r.Use); err != nil {
			return nil, fmt.Errorf("dialect.rules[%d].use: %w", i, err)
		}
		if len(r.Paths) == 0 {
			return nil, fmt.Errorf("dialect.rules[%d].paths: at least one pattern is required", i)
		}
		parsed := rule{dialect: r.Use}
		for _, text := range r.Paths {
			p, err := parsePattern(text)
			if err == nil {
				err = checkTarget(text, r.Use)
			}
			if err != nil {
				return nil, fmt.Errorf("dialect.rules[%d].paths: %w", i, err)
			}
			parsed.patterns = append(parsed.patterns, p)
		}
		rules = append(rules, parsed)
	}
	return rules, nil
}

// checkTarget refuses a pattern that ends in the plain name of a file that keeps
// another dialect, because the rule would do nothing. A wildcard may match such
// files beside others, and a "/" at the end says that the name is a directory's.
func checkTarget(text, use string) error {
	name := path.Base(text)
	if strings.HasSuffix(text, "/") || strings.ContainsAny(name, "*?[") {
		return nil
	}
	class, err := classifier.NewDefaultClassifier().Classify(name)
	if err != nil || class.Dialect == use || !oneHost(name, class.FileKind) {
		return err
	}
	return fmt.Errorf("pattern %q: a file named %s is always %s, so the rule would do nothing (for a directory of that name, end the pattern with \"/\")", text, name, class.Dialect)
}

// FlagNote says which of the named files keep another dialect than the flag asks
// for, or returns "" if none does. Directories are not looked into, so a flag for
// a whole tree gives no note.
func (c *Classifier) FlagNote(named []string) string {
	if c.flag == "" {
		return ""
	}
	var kept []string
	for _, name := range named {
		class, err := c.Classify(name)
		if err != nil || class.Dialect == c.flag {
			continue
		}
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			kept = append(kept, name)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	files := kept[0]
	if more := len(kept) - 1; more > 0 {
		files += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("note: --dialect=%s does not apply to %s: the file name already says what it is", c.flag, files)
}

// SupportsDialect implements classifier.Classifier.
func (c *Classifier) SupportsDialect(dialect string) bool { return CheckName(dialect) == nil }

// Unsure returns a classifier with the same answers that calls each of them a guess,
// for a project with a table that cannot be used. File names of one host stay certain.
func (c *Classifier) Unsure() *Classifier {
	unsure := *c
	unsure.unsure = true
	return &unsure
}

// Classify implements classifier.Classifier. ConfigPath is set when the project
// configuration decided.
func (c *Classifier) Classify(path string) (classifier.Classification, error) {
	class, err := c.names.Classify(path)
	if err != nil {
		return class, err
	}
	kind := class.FileKind
	class.Reason.By = "name"
	if oneHost(filepath.Base(path), kind) {
		return class, nil
	}
	if c.flag != "" {
		class = chosen(c.flag, path, kind, "")
		class.Reason.By = "flag"
	} else if i := firstMatch(c.rules, c.relative(path)); i >= 0 {
		class = chosen(c.rules[i].dialect, path, kind, c.config)
		class.Reason = classifier.Reason{By: "rule", File: c.config, Rule: fmt.Sprintf("dialect.rules[%d]", i)}
	} else if c.fallback != "" {
		class = chosen(c.fallback, path, kind, c.config)
		class.Reason = classifier.Reason{By: "default", File: c.config}
	} else if kind == filekind.KindBUILD || kind == filekind.KindBzl || buck2PackageName(filepath.Base(path)) {
		class = c.byMarker(class, path)
	}
	class.Unsure = class.Unsure || c.unsure
	return class, nil
}

// IsSource implements classifier.Discoverer: a walk also finds the PACKAGE files of
// Buck2.
func (c *Classifier) IsSource(path string) bool {
	if filekind.IsStarlarkFile(path) {
		return true
	}
	if !buck2PackageName(filepath.Base(path)) {
		return false
	}
	class, err := c.Classify(path)
	return err == nil && class.Dialect == buck2
}

// byMarker decides a build or extension file, which several hosts name alike, and a
// PACKAGE file, which means something to Buck2 only. Other files, such as .star, are
// plain Starlark wherever they are.
func (c *Classifier) byMarker(class classifier.Classification, path string) classifier.Classification {
	if c.markers == nil {
		return class
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return class
	}
	switch nearest := c.markers.nearest(filepath.Dir(abs)); len(nearest) {
	case 0:
	case 1:
		if class.FileKind == filekind.KindUnknown && nearest[0].dialect != buck2 {
			return class
		}
		class = chosen(nearest[0].dialect, path, class.FileKind, "")
		class.Reason = classifier.Reason{By: "marker", File: nearest[0].path}
	default:
		class.Unsure = true
		for _, f := range nearest {
			class.Reason.Conflict = append(class.Reason.Conflict, f.path)
		}
	}
	return class
}

// firstMatch returns the index of the first rule that matches path, or -1. No rule
// matches an empty path.
func firstMatch(rules []rule, path []string) int {
	return slices.IndexFunc(rules, func(r rule) bool {
		return slices.ContainsFunc(r.patterns, func(p pattern) bool { return p.match(path) })
	})
}

// relative returns the parts of path below the directory of the config file, or
// nil if it is not below it. It reads the file system only for a path that seems to
// be outside, which can be the same directory reached through a symlink.
func (c *Classifier) relative(path string) []string {
	if len(c.rules) == 0 {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	if parts := below(c.root, abs); parts != nil {
		return parts
	}
	root, rootErr := filepath.EvalSymlinks(c.root)
	dir, dirErr := filepath.EvalSymlinks(filepath.Dir(abs))
	if rootErr != nil || dirErr != nil {
		return nil
	}
	return below(root, filepath.Join(dir, filepath.Base(abs)))
}

// below returns the parts of path relative to dir, or nil if it is not below it.
func below(dir, path string) []string {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil
	}
	return strings.Split(filepath.ToSlash(rel), "/")
}

// oneHost reports whether only one host uses files of this name, so that no
// choice applies to them. The names of Sky's own files count too.
func oneHost(name string, kind filekind.Kind) bool {
	switch kind {
	case filekind.KindBUILD:
		// BUILD alone is also a name for Please, Pants and Buck2.
		return strings.HasSuffix(name, ".bazel") || strings.HasSuffix(name, ".plz")
	case filekind.KindBzl, filekind.KindUnknown:
		return false
	case filekind.KindStarlark:
		generic := slices.Contains([]string{".star", ".starlark", ".sky"}, filepath.Ext(name))
		return !generic || filekind.IsSkytest(name) || filekind.IsSkyConfig(name) || strings.HasSuffix(name, ".bara.sky")
	}
	return true
}

// chosen classifies a file that is not tied to one host as dialect. A build file
// stays one, and any other file becomes an extension file.
func chosen(dialect, path string, kind filekind.Kind, configPath string) classifier.Classification {
	class := classifier.Classification{Dialect: dialect, FileKind: filekind.KindBzl, ConfigPath: configPath}
	switch {
	case dialect == starlark:
		class.FileKind = filekind.KindStarlark
	case dialect == buck2 && (kind == filekind.KindBUILD || kind == filekind.KindUnknown && (buck2BuildName(filepath.Base(path)) || buck2PackageName(filepath.Base(path)))):
		class.FileKind = filekind.KindBUCK
	case kind == filekind.KindBUILD:
		class.FileKind = filekind.KindBUILD
	}
	return class
}

// buck2BuildName reports whether Buck2 projects use the name for build files. BUCK
// is the only default (DEFAULT_BUILDFILES in app/buck2_common/src/buildfiles.rs of
// facebook/buck2 at 588f3e828a606321a670492562b4f4c7697f2201), and [buildfile] name
// can set any other. TARGETS is the example in the documentation of .buckconfig,
// and both also come with a suffix, such as BUCK.v2.
func buck2BuildName(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	return stem == "BUCK" || stem == "TARGETS"
}

// buck2PackageName reports whether Buck2 evaluates a file of this name before the
// build file beside it: package_file_names in app/buck2_interpreter/src/paths/package.rs
// at the same revision. It has the syntax and the names of a build file, except for
// the rules of the prelude (create_env in interpreter_for_dir.rs). They share a kind, so
// a call of such a rule in a PACKAGE file is not reported.
func buck2PackageName(name string) bool { return name == "PACKAGE" || name == "BUCK_TREE" }
