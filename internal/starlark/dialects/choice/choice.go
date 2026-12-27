// Package choice decides the dialect of each file. A name that only one host uses
// settles it, and a dialect file can claim such names. For any other file the first
// answer wins: the --dialect flag, a path rule of the [dialect] table in the project
// configuration, a file pattern of a dialect file, the default of the table, the nearest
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
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/project"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

const (
	bazel    = "bazel"
	buck2    = "buck2"
	starlark = "starlark"
)

// Names returns the dialects that Sky has built in.
func Names() []string { return []string{bazel, buck2, starlark} }

// FlagHelp describes the --dialect flag of every tool.
const FlagHelp = "`dialect` of files whose name does not settle it, such as .bzl: bazel, buck2, starlark, the path of a dialect file, or a name that the [dialect] config defines. A dialect file applies to each file you name, and in a directory to those that its patterns match (default: the [dialect] config, then the nearest .buckconfig or MODULE.bazel, then the file name)"

// CheckName returns an error that lists the valid names unless name is one.
func CheckName(name string) error { return checkNameIn(name, Names()) }

func checkNameIn(name string, names []string) error {
	if slices.Contains(names, name) {
		return nil
	}
	return fmt.Errorf("unknown dialect %q (expected %s)", name, strings.Join(names, ", "))
}

// Classifier classifies files by name and by the choices of the user.
type Classifier struct {
	names    classifier.Classifier
	flag     string // the name of a dialect, or ""
	flagText string // the flag as written
	defined  *dialectfile.Set
	anyName  bool            // a dialect file is bad, so any name can be right
	named    map[string]bool // the absolute paths of the files that the user named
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
// table of the config file at configPath. It reads the dialect files that they name.
// Nil markers are for paths that are not on this file system. Without all of them it
// classifies like classifier.DefaultClassifier. It returns an error for a table that is not valid,
// also when the flag makes it irrelevant.
func New(flag string, table skyconfig.DialectConfig, configPath string, markers *Markers) (*Classifier, error) {
	c, _, err := newClassifier(flag, table, configPath, markers, false)
	return c, err
}

// NewForKinds is New for a tool that only needs the kind of each file and not the names
// of its dialect. A mistake in a dialect file of the project does not stop it. The note
// says what the mistake is, or is "".
func NewForKinds(flag string, table skyconfig.DialectConfig, configPath string, markers *Markers) (c *Classifier, note string, err error) {
	return newClassifier(flag, table, configPath, markers, true)
}

func newClassifier(flag string, table skyconfig.DialectConfig, configPath string, markers *Markers, namesOnly bool) (*Classifier, string, error) {
	c := &Classifier{names: classifier.NewDefaultClassifier(), flagText: flag, fallback: table.Default, config: configPath, markers: markers}
	note, err := c.readDefined(flag, table, namesOnly)
	if err != nil {
		return nil, "", err
	}
	if c.flag != "" {
		if err := c.checkName(c.flag); err != nil {
			return nil, "", err
		}
	}
	if c.rules, err = c.parseTable(table); err != nil {
		return nil, "", fmt.Errorf("config %s: %w", configPath, err)
	}
	if len(c.rules) > 0 {
		if c.root, err = filepath.Abs(filepath.Dir(configPath)); err != nil {
			return nil, "", fmt.Errorf("config %s: %w", configPath, err)
		}
	}
	return c, note, nil
}

// parseTable checks the table and returns its rules.
func (c *Classifier) parseTable(table skyconfig.DialectConfig) ([]rule, error) {
	if table.Default != "" {
		if err := c.checkName(table.Default); err != nil {
			return nil, fmt.Errorf("dialect.default: %w", err)
		}
	}
	var rules []rule
	for i, r := range table.Rules {
		if err := c.checkName(r.Use); err != nil {
			return nil, fmt.Errorf("dialect.rules[%d].use: %w", i, err)
		}
		if len(r.Paths) == 0 {
			return nil, fmt.Errorf("dialect.rules[%d].paths: at least one pattern is required", i)
		}
		parsed := rule{dialect: r.Use}
		for _, text := range r.Paths {
			p, err := parsePattern(text)
			if err == nil {
				err = c.checkTarget(text, r.Use)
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
func (c *Classifier) checkTarget(text, use string) error {
	name := path.Base(text)
	if strings.HasSuffix(text, "/") || strings.ContainsAny(name, "*?[") {
		return nil
	}
	class, err := c.names.Classify(name)
	if err != nil {
		return err
	}
	class, settled := c.settled(name, class)
	if class.Dialect == use || !settled && !(oneHost(name, class.FileKind) && builtIn(use)) {
		return nil
	}
	return fmt.Errorf("pattern %q: a file named %s is always %s, so the rule would do nothing (for a directory of that name, end the pattern with \"/\")", text, name, class.Dialect)
}

// flagNote says which of the named files keep another dialect than the flag asks
// for, or returns "" if none does. Directories are not looked into, so a flag for
// a whole tree gives no note.
func (c *Classifier) flagNote(named []string) string {
	if c.flag == "" {
		return ""
	}
	var kept []string
	why := "the file name"
	for _, name := range named {
		class, err := c.Classify(name)
		if err != nil || class.Dialect == c.flag {
			continue
		}
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			if len(kept) == 0 && class.Reason.By == "definition" {
				why = class.Reason.File
			}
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
	return fmt.Sprintf("note: --dialect=%s does not apply to %s: %s already says what it is", c.flagText, files, why)
}

// SupportsDialect implements classifier.Classifier.
func (c *Classifier) SupportsDialect(dialect string) bool { return c.checkName(dialect) == nil }

// Unsure returns a classifier with the same answers that calls each of them a guess,
// for a project with a table that cannot be used. File names of one host stay
// certain, and so does what the flag decides.
func (c *Classifier) Unsure() *Classifier {
	unsure := *c
	unsure.unsure = true
	return &unsure
}

// Classify implements classifier.Classifier. ConfigPath is set when the project
// configuration decided.
func (c *Classifier) Classify(path string) (classifier.Classification, error) {
	class, err := c.classify(path)
	if err == nil && class.Ownership == "" {
		class.Ownership = "decided"
	}
	return class, err
}

func (c *Classifier) classify(path string) (classifier.Classification, error) {
	class, err := c.names.Classify(path)
	if err != nil {
		return class, err
	}
	class.Reason.By = "name"
	base := filepath.Base(path)
	flagFile := c.defined.File(c.flag)
	if flagFile != nil && (len(c.named) > 0 && c.named[absolute(path)] || !owned(base, class) && flagFile.Matches(base)) {
		class = c.definedClass(c.flag)
		class.Reason = classifier.Reason{By: "flag"}
		return class, nil
	}
	class, settled := c.settled(base, class)
	if settled {
		return class, nil
	}
	class = c.choose(path, class)
	if c.unsure {
		// The unavailable table might have overridden even conflicting markers.
		class.Unsure = true
		class.Ownership = "uncertain"
	}
	return class, nil
}

// choose goes through the choices for a file whose name does not settle it.
func (c *Classifier) choose(path string, class classifier.Classification) classifier.Classification {
	base, kind := filepath.Base(path), class.FileKind
	// A flag for a whole tree does not apply to the files of another host. If the
	// dialect says which files it has, it gets no others.
	host := oneHost(base, kind)
	if flagFile := c.defined.File(c.flag); c.flag != "" && (flagFile == nil || len(flagFile.Patterns) == 0) {
		if !host {
			class = chosen(c.flag, path, kind, "")
			class.Reason = classifier.Reason{By: "flag"}
		}
		return class
	}
	if i := firstMatch(c.rules, c.relative(path)); i >= 0 {
		if dialect := c.rules[i].dialect; !host || !builtIn(dialect) {
			class = chosen(dialect, path, kind, c.config)
			class.Reason = classifier.Reason{By: "rule", File: c.config, Rule: fmt.Sprintf("dialect.rules[%d]", i)}
		}
		return class
	}
	if name := c.defined.ForFile(base); name != "" {
		return c.definedClass(name)
	}
	switch {
	case host:
	case c.fallback != "":
		class = chosen(c.fallback, path, kind, c.config)
		class.Reason = classifier.Reason{By: "default", File: c.config}
	case kind == filekind.KindBUILD || kind == filekind.KindBzl || buck2PackageName(base):
		class = c.byMarker(class, path)
	}
	return class
}

// Markers is the shared project marker cache used by the classifier.
type Markers = project.Markers

// NewMarkers returns an empty cache for one run of a tool.
func NewMarkers() *Markers { return project.NewMarkers() }

// IsMarkerName reports whether a change may affect host selection or load roots.
func IsMarkerName(name string) bool { return project.IsMarkerName(name) }

// byMarker decides a build or extension file, which several hosts name alike, and a
// PACKAGE file, which means something to Buck2 only. Other files, such as .star, are
// plain Starlark wherever they are.
func (c *Classifier) byMarker(class classifier.Classification, path string) classifier.Classification {
	class.Ownership = "uncertain" // no local marker search possible
	if c.markers == nil {
		return class
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return class
	}
	owner := c.markers.Owner(abs)
	switch {
	case len(owner.Conflict) > 0:
		class.Ownership = "conflicting"
		class.Unsure = true
		class.Reason.Conflict = owner.Conflict
	case owner.Dialect == "":
		class.Ownership = "unowned"
	case class.FileKind != filekind.KindUnknown || owner.Dialect == buck2:
		class = chosen(owner.Dialect, path, class.FileKind, "")
		class.Reason = classifier.Reason{By: "marker", File: owner.Marker}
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
	case dialect == starlark || !builtIn(dialect):
		class.FileKind = filekind.KindStarlark
	case dialect == buck2 && (kind == filekind.KindBUILD || Buck2BuildFile(path)):
		class.FileKind = filekind.KindBUCK
	case kind == filekind.KindBUILD:
		class.FileKind = filekind.KindBUILD
	}
	return class
}

// Buck2BuildFile reports whether path has a name that only Buck2, of the dialects that Sky
// has, uses for its build and package files.
func Buck2BuildFile(path string) bool {
	name := filepath.Base(path)
	kind := filekind.FromFilename(name)
	return kind == filekind.KindBUCK || kind == filekind.KindUnknown && (buck2BuildName(name) || buck2PackageName(name))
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
