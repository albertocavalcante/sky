package lsp

import (
	"slices"
	"strings"

	"github.com/bazel-contrib/buildtools/v10/build"

	"github.com/albertocavalcante/sky/internal/mdfence"
	"github.com/albertocavalcante/sky/internal/protocol"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectnames"
	"github.com/albertocavalcante/sky/internal/starlark/docgen"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/treewalk"
)

// dialectDefiner is a classifier that knows the dialect files of a project.
type dialectDefiner interface {
	definedFor(path string) *dialectfile.Set
}

// definedDialect provides the names of a dialect that a file describes, together with
// those of core Starlark.
type definedDialect struct {
	name  string
	set   *dialectfile.Set
	names *dialectfile.Dialect
	core  builtins.Provider
}

var (
	_ builtins.Provider            = definedDialect{}
	_ builtins.ModuleProvider      = definedDialect{}
	_ builtins.EnvironmentProvider = definedDialect{}
)

// definedDialect returns the dialect of path if a file of the project describes it.
func (s *Server) definedDialect(path string) (definedDialect, bool) {
	definer, ok := s.classifier.(dialectDefiner)
	if !ok {
		return definedDialect{}, false
	}
	name, set := classify(s.classifier, path).Dialect, definer.definedFor(path)
	names := set.Dialect(name)
	return definedDialect{name, set, names, s.builtins}, names != nil
}

// providerFor returns the provider of the names in a document.
func (s *Server) providerFor(uri string) builtins.Provider {
	path := uriToPath(uri)
	if d, ok := s.definedDialect(path); ok {
		return d
	}
	p, ok := s.builtins.(builtins.ProjectProvider)
	if !ok || s.dialects == nil || !strings.HasPrefix(uri, "file://") {
		return s.builtins
	}
	class := classify(s.classifier, path)
	if class.Ownership == "decided" {
		if root := s.dialects.markers.ProjectRoot(path, class.Dialect); root != "" {
			return p.ForProject(root)
		}
	}
	return s.builtins
}

func (d definedDialect) SupportedDialects() []string { return []string{d.name} }

func (d definedDialect) Builtins(string, filekind.Kind) (builtins.Builtins, error) {
	b := dialectnames.Builtins(d.names)
	if d.core == nil {
		return b, nil
	}
	core, err := d.core.Builtins("starlark", filekind.KindStarlark)
	if err != nil {
		return b, nil
	}
	env, _ := d.Environment(d.name, filekind.KindStarlark)
	for _, fn := range core.Functions {
		if !slices.Contains(env.Names, fn.Name) && !slices.Contains(env.MissingCore, fn.Name) {
			b.Functions = append(b.Functions, fn)
		}
	}
	for _, typ := range core.Types {
		if !slices.Contains(env.Names, typ.Name) && !slices.Contains(env.MissingCore, typ.Name) {
			b.Types = append(b.Types, typ)
		}
	}
	for _, field := range core.Globals {
		if !slices.Contains(env.Names, field.Name) {
			b.Globals = append(b.Globals, field)
		}
	}
	return b, nil
}

func (d definedDialect) Modules(string, filekind.Kind) []builtins.TypeDef {
	return dialectnames.Modules(d.names)
}

func (d definedDialect) Environment(_ string, kind filekind.Kind) (builtins.Environment, bool) {
	return dialectnames.Provider{Set: d.set}.Environment(d.name, kind)
}

// hover describes a name of the dialect, such as "env.region", or returns "". The text
// comes from a project that nobody has checked, so it is escaped like a docstring.
func (d definedDialect) hover(name string) string {
	n, ok := dialectnames.Lookup(d.names, name)
	if !ok {
		return ""
	}
	text := name + ": " + n.Type
	if n.Kind == dialectfile.Function {
		sig := dialectnames.Signature(n)
		sig.Name = name
		text = signatureText(sig)
	}
	return mdfence.Starlark(text) + "\n" + docgen.EscapeMarkdown(dialectnames.Doc(n))
}

// selectorAt matches the member name only. The receiver has its own binding.
func selectorAt(file *build.File, lines *lineIndex, word string, pos protocol.Position) (*build.DotExpr, *protocol.Range) {
	var selector *build.DotExpr
	var found *protocol.Range
	treewalk.Walk(file, func(node build.Expr, _ []build.Expr) {
		dot, ok := node.(*build.DotExpr)
		if !ok || dot.Name != word || found != nil {
			return
		}
		r := definitionRange(lines, &build.Ident{Name: dot.Name, NamePos: dot.NamePos})
		if r.Start.Line != pos.Line || pos.Character < r.Start.Character || pos.Character > r.End.Character {
			return
		}
		selector, found = dot, &r
	})
	return selector, found
}

// memberAt returns the full name of the member at a position, such as "env.region",
// and its range, if it starts with a name that the file does not bind.
func memberAt(file *build.File, lines *lineIndex, word string, pos protocol.Position) (string, *protocol.Range) {
	dot, at := selectorAt(file, lines, word, pos)
	if dot == nil {
		return "", nil
	}
	parts := []string{dot.Name}
	for x := dot.X; ; {
		switch e := x.(type) {
		case *build.DotExpr:
			parts, x = append(parts, e.Name), e.X
			continue
		case *build.Ident:
			start := definitionRange(lines, e).Start
			if target, _, use := bindingAt(file, lines, e.Name, start); target == nil && use != nil {
				parts = append(parts, e.Name)
				slices.Reverse(parts)
				return strings.Join(parts, "."), at
			}
		}
		return "", nil
	}
}
