package choice

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/skyconfig"
	"github.com/albertocavalcante/sky/internal/starlark/classifier"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/formatstyle"
)

var _ classifier.Discoverer = (*Classifier)(nil)

// CheckFlag checks a value of --dialect as far as possible without the project
// configuration, which can define more names. New does the rest.
func CheckFlag(value string) error {
	if value == "" {
		return CheckName(value)
	}
	return nil
}

// NeedsTable reports whether New needs the [dialect] table for a value of --dialect. A
// table can define the name, and it decides about the files that the dialect does not
// claim.
func NeedsTable(flag string) bool { return !builtIn(flag) }

// isPath tells the path of a dialect file from a name, which has none of these.
func isPath(flag string) bool { return strings.ContainsAny(flag, `./\`) }

// readDefined reads the dialect files of the table and the one that the flag names, and
// sets the name of the dialect that the flag asks for. The file of the flag wins over
// one of the project with the same name or the same file patterns.
//
// With namesOnly, a mistake in a file of the project is not an error but a note.
func (c *Classifier) readDefined(flag string, table skyconfig.DialectConfig, namesOnly bool) (note string, err error) {
	files, err := dialectfile.ReadProject(filepath.Dir(c.config), table.Definitions)
	if err != nil {
		err = fmt.Errorf("config %s: dialect.definitions: %w", c.config, err)
		if !namesOnly {
			return "", err
		}
		note = err.Error()
		c.unread = true
	}
	c.flag = flag
	if isPath(flag) {
		named, err := dialectfile.Read(flag)
		if err != nil {
			return "", fmt.Errorf("--dialect: %w", err)
		}
		c.flag = named.Name
		files = slices.DeleteFunc(files, func(f *dialectfile.File) bool { return f.Name == named.Name })
		claimed := map[string]bool{}
		for _, p := range named.Patterns {
			claimed[p.Text] = true
		}
		for _, f := range files {
			f.Patterns = slices.DeleteFunc(f.Patterns, func(p dialectfile.Pattern) bool { return claimed[p.Text] })
		}
		files = append([]*dialectfile.File{named}, files...)
	}
	c.defined, err = dialectfile.NewSet(files, Names())
	if err != nil {
		if !namesOnly {
			return "", err
		}
		if note == "" {
			note = err.Error()
		}
		c.defined = dialectfile.Unchecked(files)
	}
	// The dialect of a file that cannot be read has an unknown name.
	c.anyName = note != ""
	return note, nil
}

// Unread reports whether a dialect file of the project could not be read. Then Sky does
// not know which files it describes, or how the host formats them.
func (c *Classifier) Unread() bool { return c.unread }

// Defined returns the dialects that files describe.
func (c *Classifier) Defined() *dialectfile.Set { return c.defined }

// AllowsWhile reports whether the files of a dialect can have while statements.
// Extension, not in the Starlark spec: starlark-go has it by option. A dialect file
// switches it on; no dialect that Sky has built in does.
func (c *Classifier) AllowsWhile(dialect string) bool {
	d := c.defined.Dialect(dialect)
	return d != nil && slices.Contains(d.Syntax, "while")
}

// Style returns how the formatter of the host writes the files of a dialect.
func (c *Classifier) Style(dialect string) formatstyle.Style {
	// The name of a built-in dialect in a file is a mistake. It must not change BUILD files.
	if builtIn(dialect) {
		return formatstyle.Style{}
	}
	return c.defined.Style(dialect)
}

// FlagDialect returns the name of the dialect that the --dialect flag asks for, or "".
func (c *Classifier) FlagDialect() string { return c.flag }

// Warnings returns what is probably a mistake in the dialect files.
func (c *Classifier) Warnings() []string {
	warnings := slices.Clone(c.defined.Warnings())
	for _, f := range c.defined.Files() {
		for _, p := range f.Patterns {
			// A name that the pattern matches stands for all of them.
			name := strings.NewReplacer("*", "x", "?", "x").Replace(p.Text)
			if class, err := c.names.Classify(name); err == nil && owned(name, class) {
				warnings = append(warnings, f.At(p, "file pattern %q has no effect: files with such a name always belong to %s", p.Text, owner(name, class)))
			}
		}
	}
	return warnings
}

// NameFiles tells the classifier which paths the user gave on the command line. A
// dialect from a file applies to the files among them, whatever their names are. It
// returns a note if the flag asks for a dialect that such a file does not get, or "".
func (c *Classifier) NameFiles(paths []string) (note string) {
	c.named = map[string]bool{}
	if c.flag == "" || builtIn(c.flag) {
		return c.flagNote(paths)
	}
	for _, path := range paths {
		matches := []string{path}
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			matches, _ = filepath.Glob(path)
		}
		for _, match := range matches {
			if info, err := os.Stat(match); err == nil && !info.IsDir() {
				c.named[c.absolute(match)] = true
			}
		}
	}
	return ""
}

func (c *Classifier) absolute(path string) string {
	abs, err := c.dir.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

// known returns the names that the user can choose in this project.
func (c *Classifier) known() []string { return slices.Concat(Names(), c.defined.Names()) }

func (c *Classifier) checkName(name string) error {
	if c.anyName {
		return nil
	}
	return checkNameIn(name, c.known())
}

// builtIn reports whether a dialect is part of Sky and not described by a file.
func builtIn(dialect string) bool { return slices.Contains(Names(), dialect) }

// settled classifies a file whose name alone decides: one that Sky knows, or one that
// a dialect file claims. A dialect file cannot claim the names that are owned, such as
// MODULE.bazel and Sky's own files. General names such as *.star are left to the choices of the user.
func (c *Classifier) settled(base string, class classifier.Classification) (classifier.Classification, bool) {
	if owned(base, class) {
		return class, true
	}
	if general(base, class.FileKind) && !oneHost(base, class.FileKind) {
		return class, false
	}
	if name := c.defined.ForFile(base); name != "" {
		return c.definedClass(name), true
	}
	return class, false
}

// owned reports whether a file with this name always belongs to Bazel, Buck2 or Sky.
// Other hosts, which Sky only knows by the names of their files, can have a dialect
// file. BUCK and PACKAGE are Buck2's too, but another tool can use such plain names.
func owned(base string, class classifier.Classification) bool {
	return oneHost(base, class.FileKind) && class.FileKind != filekind.KindBUCK &&
		(class.Dialect != starlark || class.FileKind == filekind.KindSkyI || filekind.IsSkytest(base) || filekind.IsSkyConfig(base))
}

// owner names whose file an owned name is.
func owner(base string, class classifier.Classification) string {
	if class.Dialect == starlark {
		return "Sky itself"
	}
	return class.Dialect
}

// general reports whether files of any host can have such a name.
func general(base string, kind filekind.Kind) bool {
	return kind == filekind.KindBzl || kind == filekind.KindBUILD ||
		slices.Contains([]string{".star", ".starlark", ".sky"}, filepath.Ext(base))
}

func (c *Classifier) definedClass(name string) classifier.Classification {
	return classifier.Classification{
		Dialect: name, FileKind: filekind.KindStarlark, ConfigPath: c.config,
		Reason: classifier.Reason{By: "definition", File: c.defined.File(name).Path},
	}
}

// IsSource implements classifier.Discoverer: a walk also finds the files that a
// dialect file claims, and the PACKAGE files of Buck2, while skipping template files.
func (c *Classifier) IsSource(path string) bool {
	base := filepath.Base(path)
	if filekind.IsTemplateFile(base) {
		return false
	}
	if filekind.IsStarlarkFile(base) || c.defined.ForFile(base) != "" {
		return true
	}
	if !buck2PackageName(base) {
		return false
	}
	class, err := c.Classify(path)
	return err == nil && class.Dialect == buck2
}
