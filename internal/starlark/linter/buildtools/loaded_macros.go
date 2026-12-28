package buildtools

import (
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"
	"github.com/bazel-contrib/buildtools/v10/labels"
	"github.com/bazel-contrib/buildtools/v10/warn"
)

// loadedSymbol is a name that a file defines, by the path of the file.
type loadedSymbol struct{ path, name string }

// unnamedMacros runs the unnamed-macro check. It has to know which loaded symbols
// are rules or macros. To find out, upstream reads every function of the files
// behind the loads, on each edit. The shared reader keeps the answers instead.
func (l *loads) unnamedMacros(f *build.File, check unnamedMacroCheck) []*warn.LinterFinding {
	alone := func(f *build.File, reader *warn.FileReader) []*warn.LinterFinding {
		stats.macros.Add(1)
		return unnamedMacroFindings(f, reader, check)
	}
	return l.runShared(f, allFiles, alone, func(f *build.File, r *sharedReader) []*warn.LinterFinding {
		if known := r.knownMacros(f, check); known != nil {
			if found := unnamedMacroFindings(f, known.reader, check); known.complete() {
				return found
			}
		}
		return alone(f, r.FileReader)
	})
}

// knownMacros stands in for the files that f loads.
type knownMacros struct {
	*sharedReader
	reader  *warn.FileReader
	unknown []*build.LoadStmt // by the number in the path of the file that stands for it
	odd     bool              // a load asks for something that is not a name
}

// unknownPrefix starts the paths of files that do not exist. Each stands for one
// loaded symbol, so that the check only looks into the files behind a symbol, like
// upstream, if it needs to know whether that one is a rule or macro.
const unknownPrefix = "<loaded symbol> "

// knownMacros returns a reader in which the files that f loads only declare the
// rules and macros that f loads from them, as rules.
//
// It returns nil if the check needs the files themselves: in the first run that
// reads them, so that a single run does no extra work, and if they lead back to f,
// because then an edit of f can change the answers.
func (r *sharedReader) knownMacros(f *build.File, check unnamedMacroCheck) *knownMacros {
	run := r.cache.run.id
	if f.Type != build.TypeBzl || f.Label == "" || r.only == run || r.walker != run ||
		r.walked[labelPath(labels.Label{Package: f.Pkg, Target: f.Label})] {
		return nil
	}
	for _, label := range loadedLabels(f, f.Pkg) {
		if strings.HasPrefix(labelPath(label), unknownPrefix) {
			return nil
		}
	}
	k := &knownMacros{sharedReader: r}
	k.reader = warn.NewFileReader(func(path string) ([]byte, error) {
		if number, ok := strings.CutPrefix(path, unknownPrefix); ok {
			i, err := strconv.Atoi(number)
			if err != nil || i < 0 || i >= len(k.unknown) {
				return nil, fs.ErrNotExist
			}
			if k.findMacro(f, k.unknown[i], check) {
				return []byte("found = rule()\n"), nil
			}
			return nil, nil
		}
		return []byte(k.declare(f, path)), nil
	})
	return k
}

// complete reports whether the findings with the reader are right. A file that was
// read for them can lead back to f, which the next run finds out.
func (k *knownMacros) complete() bool {
	return !k.odd && k.parsed == k.walkedAt
}

// declare returns the source that stands in for the file at path.
func (k *knownMacros) declare(f *build.File, path string) string {
	var source strings.Builder
	declared := make(map[string]bool)
	for _, stmt := range f.Stmt {
		load, ok := stmt.(*build.LoadStmt)
		if !ok {
			continue
		}
		if label, ok := loadedLabel(load, f.Pkg); !ok || labelPath(label) != path {
			continue
		}
		for _, from := range load.From {
			if declared[from.Name] {
				continue
			}
			declared[from.Name] = true
			macro, known := k.macros[loadedSymbol{path, from.Name}]
			switch {
			case macro:
				source.WriteString(from.Name + " = rule()\n")
			case known:
			case !isIdentifier(from.Name):
				k.odd = true
				return ""
			default:
				fmt.Fprintf(&source, "load(\"//:%s%d\", %s = \"found\")\n", unknownPrefix, len(k.unknown), from.Name)
				k.unknown = append(k.unknown, &build.LoadStmt{
					Module: load.Module, From: []*build.Ident{from}, To: []*build.Ident{{Name: "loaded"}},
				})
			}
		}
	}
	return source.String()
}

// findMacro finds out whether the only symbol of load, in a file of the package of
// f, is a rule or macro. If its file leads back to f, this reads f from the disk.
//
// The check is always right about the first function that it looks at. So it looks
// at one that has no name argument and only calls the symbol.
func (r *sharedReader) findMacro(f *build.File, load *build.LoadStmt, check unnamedMacroCheck) bool {
	stats.macros.Add(1)
	probe := &build.File{Path: f.Path, Pkg: f.Pkg, Label: f.Label + " probe", Type: build.TypeBzl}
	probe.Stmt = []build.Expr{load, &build.DefStmt{
		Name:     "caller",
		Function: build.Function{Body: []build.Expr{&build.CallExpr{X: load.To[0]}}},
	}}
	found := len(check(probe, r.FileReader)) > 0

	if r.macros == nil {
		r.macros = make(map[loadedSymbol]bool)
	}
	label, _ := loadedLabel(load, f.Pkg)
	r.macros[loadedSymbol{labelPath(label), load.From[0].Name}] = found
	r.grow(entryBytes)
	return found
}

// isIdentifier reports whether name can stand on its own in a statement. A load
// can ask for any string.
func isIdentifier(name string) bool {
	tree, err := build.ParseBzl("", []byte(name+"\n"))
	if err != nil || len(tree.Stmt) != 1 {
		return false
	}
	ident, ok := tree.Stmt[0].(*build.Ident)
	return ok && ident.Name == name
}
