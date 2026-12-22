package dialectfile_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
)

const root = "../../../.."

// The files in the folder dialects describe hosts well enough that a misspelt name
// is an error: none of them says that there are more names at the top level.
func TestShippedDialects(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(root, "dialects", "*.pyi"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no dialect files: %v", err)
	}
	var files []*dialectfile.File
	for _, path := range paths {
		f, err := dialectfile.Read(path)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
		if f.Name+".pyi" != filepath.Base(path) || f.More || len(f.Patterns) == 0 {
			t.Errorf("%s: name %q, more names %v, patterns %v", path, f.Name, f.More, f.Patterns)
		}
		classes := map[string]bool{}
		for _, c := range f.Classes {
			classes[c.Name] = true
		}
		check := func(prefix string, decls []dialectfile.Decl) {
			for _, d := range decls {
				if d.Doc == "" && d.Kind == dialectfile.Value && classes[d.Type] {
					continue // the class says it, which is looked at below
				}
				if d.Doc == "" || len(d.Doc) > 120 {
					t.Errorf("%s: %s%s needs a short description: %q", path, prefix, d.Name, d.Doc)
				}
			}
		}
		check("", f.Decls)
		for _, c := range f.Classes {
			if c.Doc == "" {
				t.Errorf("%s: class %s needs a short description", path, c.Name)
			}
			check(c.Name+".", c.Members)
		}
	}
	set, err := dialectfile.NewSet(files, []string{"bazel", "buck2", "starlark"})
	if err != nil {
		t.Fatal(err)
	}
	if warnings := set.Warnings(); len(warnings) != 0 {
		t.Errorf("warnings: %q", warnings)
	}
}

// Sky learns about these hosts from data only. The exceptions are the names of their
// files, which Sky finds and formats without a dialect.
func TestNoHostNamesInCode(t *testing.T) {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skip("the source tree is not here")
	}
	host := regexp.MustCompile(`(?i)tilt|copybara|\bbara\b`)
	allowed := []string{
		`internal/starlark/dialects/choice/choice.go: return !generic || filekind.IsSkytest(name) || filekind.IsSkyConfig(name) || strings.HasSuffix(name, ".bara.sky")`,
		`internal/starlark/filekind/filekind.go: case "Tiltfile":`,
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != root && strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(text)) {
			if host.MatchString(line) {
				found = append(found, filepath.ToSlash(rel)+": "+strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	if !slices.Equal(found, allowed) {
		t.Errorf("hosts in Go code:\n%s", strings.Join(found, "\n"))
	}
}

// The examples in the documentation are dialect files, and the first is as short as it
// promises.
func TestDocumentedExamples(t *testing.T) {
	page, err := os.ReadFile(filepath.Join(root, "docs/website/src/content/docs/reference/dialect-files.mdx"))
	if err != nil {
		t.Skip("the source tree is not here")
	}
	examples := regexp.MustCompile("(?s)```python\n(.*?)```").FindAllStringSubmatch(string(page), -1)
	if len(examples) < 3 || strings.Count(examples[0][1], "\n") > 10 {
		t.Errorf("%d examples", len(examples))
	}
	for _, example := range examples {
		f, err := dialectfile.Parse("example", []byte(example[1]))
		if err != nil {
			t.Errorf("%v in\n%s", err, example[1])
			continue
		}
		set, err := dialectfile.NewSet([]*dialectfile.File{f}, nil)
		if err != nil || len(set.Warnings()) != 0 || !strings.Contains(example[1], "format = 1") {
			t.Errorf("%v, %q in\n%s", err, set.Warnings(), example[1])
		}
	}
	for _, name := range dialectfile.CoreTypes {
		if !regexp.MustCompile("`" + name + "[`[]").Match(page) {
			t.Errorf("type %s is not documented", name)
		}
	}
}

// Other hosts have shapes that Tilt and Copybara do not have.
func TestOtherShapes(t *testing.T) {
	for name, want := range map[string]struct{ globals, members string }{
		"constructors": {"PortSpec start time", "time.parse"},
		"modules":      {"proto yaml json entry", "proto.package proto.text proto.text.encode proto.text.decode yaml.encode yaml.decode json.encode json.decode"},
	} {
		f, err := dialectfile.Read(filepath.Join("testdata", name+".pyi"))
		if err != nil {
			t.Fatal(err)
		}
		set, err := dialectfile.NewSet([]*dialectfile.File{f}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if warnings := set.Warnings(); len(warnings) != 0 {
			t.Errorf("%s: warnings %q", name, warnings)
		}
		var globals, members []string
		var visit func(prefix string, of *dialectfile.Type)
		visit = func(prefix string, of *dialectfile.Type) {
			if of == nil {
				return
			}
			for _, n := range of.Names {
				members = append(members, prefix+n.Name)
				visit(prefix+n.Name+".", n.Of)
			}
		}
		for _, n := range set.Dialect(f.Name).Names {
			globals = append(globals, n.Name)
			visit(n.Name+".", n.Of)
		}
		if got := strings.Join(globals, " "); got != want.globals {
			t.Errorf("%s: globals %s", name, got)
		}
		if got := strings.Join(members, " "); got != want.members {
			t.Errorf("%s: members %s", name, got)
		}
	}
}
