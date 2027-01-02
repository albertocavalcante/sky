// Package checker provides static analysis for Starlark files.
//
// Unlike the linter (which uses buildtools for style checks), the checker
// uses starlark-go's resolver for proper semantic analysis including:
//   - Undefined name detection
//   - Unused binding detection
//   - Scope analysis
//   - (Future) Type checking
package checker

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/albertocavalcante/sky/internal/starlark/annotation"
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/escape"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"github.com/albertocavalcante/sky/internal/starlark/fstring"
	"github.com/albertocavalcante/sky/internal/starlark/source"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

// Diagnostic represents a single issue found during checking.
type Diagnostic struct {
	// Pos is the position of the issue in the source file.
	Pos syntax.Position

	// End is the end position (if known), otherwise equals Pos.
	End syntax.Position

	// Related identifies the original location of a repeated key, if known.
	Related *RelatedLocation

	// Suggestion is a review-only replacement, if known.
	Suggestion *Suggestion

	// Severity indicates the severity of the issue.
	Severity Severity

	// Code is a unique identifier for this diagnostic type.
	Code string

	// Message is a human-readable description of the issue.
	Message string

	// Unbound is the name that is not defined, if that is the issue.
	Unbound string
}

// RelatedLocation is an exclusive source range with a human-readable label.
type RelatedLocation struct {
	Pos, End syntax.Position
	Label    string
}

// Suggestion describes a possible replacement that requires review.
type Suggestion struct {
	Expected, Replacement, Applicability string
}

// ValidRange reports whether the coordinates form a nonempty range in one file.
// Coordinates are 1-based Unicode code points; the end is exclusive.
func ValidRange(pos, end syntax.Position) bool {
	return pos.Filename() == end.Filename() && pos.Line > 0 && pos.Col > 0 &&
		end.Line > 0 && end.Col > 0 && (end.Line > pos.Line || end.Line == pos.Line && end.Col > pos.Col)
}

// Severity indicates the severity of a diagnostic.
type Severity int

const (
	SeverityError Severity = iota
	SeverityWarning
	SeverityInfo
)

func (s Severity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInfo:
		return "info"
	default:
		return "unknown"
	}
}

// Result holds the results of checking one or more files.
type Result struct {
	// Diagnostics contains all issues found.
	Diagnostics []Diagnostic

	// FileCount is the number of files that were checked.
	FileCount int
}

// HasErrors returns true if any diagnostic is an error.
func (r *Result) HasErrors() bool {
	for _, d := range r.Diagnostics {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// ErrorCount returns the number of error-level diagnostics.
func (r *Result) ErrorCount() int {
	count := 0
	for _, d := range r.Diagnostics {
		if d.Severity == SeverityError {
			count++
		}
	}
	return count
}

// WarningCount returns the number of warning-level diagnostics.
func (r *Result) WarningCount() int {
	count := 0
	for _, d := range r.Diagnostics {
		if d.Severity == SeverityWarning {
			count++
		}
	}
	return count
}

// Options configures the checker behavior.
type Options struct {
	// FileOptions controls per-file Starlark syntax and resolution. Nil uses
	// the default options with set enabled.
	FileOptions *syntax.FileOptions

	// Predeclared is a set of names that are predeclared in the module.
	// These are typically builtins provided by the host application.
	Predeclared map[string]bool

	// Signatures describes predeclared functions with known arguments.
	Signatures map[string]builtins.Signature

	// Namespaces describes the members of predeclared names. Any other member of a
	// namespace that is not open is reported.
	Namespaces map[string]*builtins.Namespace

	// Universal is a set of universal names available everywhere.
	// These are typically core Starlark builtins like 'len', 'str', etc.
	Universal map[string]bool

	// Openness says whether the host may predeclare names that Predeclared
	// does not list. Where it may, an unbound name is a warning with code
	// "unknown-name" instead of an error with code "undefined": every
	// unbound name when Open, only a called one when OpenCallees.
	Openness builtins.Openness

	// Escapes says which host-specific escapes string literals may have beyond
	// what go.starlark.net accepts.
	Escapes builtins.EscapeSyntax

	// RebindGlobals accepts more than one binding of a top-level name.
	RebindGlobals bool

	// FStrings accepts f-strings, an extension that is not in the Starlark spec.
	FStrings bool

	// Syntax lists constructs the host rejects in the file, reported as
	// errors with code "rejected-syntax".
	Syntax builtins.SyntaxRules

	// Types says which type annotations are accepted. The names in them are
	// checked for ResolvedTypes only.
	Types builtins.TypeSyntax

	// Files says what is checked in the message for an annotation that is not
	// accepted, such as "the starlark dialect". Empty means "this file".
	Files string

	// BazelContracts selects which Bazel-specific static contract checks run.
	// The zero value disables them for non-Bazel dialects.
	BazelContracts BazelContracts

	// Dialect names the Starlark dialect being checked (e.g., "bazel",
	// "buck2", "starlark"). Empty falls back to inferring Bazel file kinds
	// from the checked filename.
	Dialect string

	// GuessedHost says that Dialect is not certain. See ForGuessedHost.
	GuessedHost bool

	// ReportUnused enables reporting of unused bindings.
	ReportUnused bool
}

// DefaultOptions returns sensible default options.
func DefaultOptions() Options {
	return Options{
		Predeclared:  make(map[string]bool),
		Universal:    defaultUniversal(),
		ReportUnused: true,
	}
}

// defaultUniversal returns the set of Starlark universal builtins.
func defaultUniversal() map[string]bool {
	names := make(map[string]bool)
	for _, name := range builtins.CoreNames() {
		names[name] = true
	}
	return names
}

// Checker performs static analysis on Starlark files.
type Checker struct {
	opts Options
}

// New creates a new Checker with the given options.
func New(opts Options) *Checker {
	opts.Predeclared = maps.Clone(opts.Predeclared)
	opts.Signatures = maps.Clone(opts.Signatures)
	for name, sig := range opts.Signatures {
		sig.Params = slices.Clone(sig.Params)
		opts.Signatures[name] = sig
	}
	opts.Universal = maps.Clone(opts.Universal)
	fileOpts := syntax.FileOptions{Set: true}
	if opts.FileOptions != nil {
		fileOpts = *opts.FileOptions
	}
	opts.FileOptions = &fileOpts
	return &Checker{opts: opts}
}

// Types says which type annotations the files of c may have.
func (c *Checker) Types() builtins.TypeSyntax { return c.opts.Types }

// isBazelDialect reports whether f is being checked under a Bazel dialect.
// An explicit Options.Dialect takes precedence; otherwise Bazel file kinds
// (.bzl, BUILD, WORKSPACE, MODULE.bazel, .scl, etc.) are inferred from f.Path.
func (c *Checker) isBazelDialect(f *syntax.File) bool {
	if d := strings.ToLower(strings.TrimSpace(c.opts.Dialect)); d != "" {
		switch d {
		case "bazel", "bzl", "build", "workspace", "bzlmod", "scl":
			return true
		default:
			return false
		}
	}
	return f != nil && filekind.FromFilename(f.Path).IsBazel()
}

// staticBugSeverity returns SeverityError on Bazel dialects and SeverityWarning
// on non-Bazel dialects (such as plain starlark-go .star files where runtime
// errors are accepted statically by the parser and resolver).
func (c *Checker) staticBugSeverity(f *syntax.File) Severity {
	if c.isBazelDialect(f) {
		return SeverityError
	}
	return SeverityWarning
}

// CheckFile checks a single file and returns diagnostics.
func (c *Checker) CheckFile(filename string, src []byte) (diagnostics []Diagnostic, checkErr error) {
	// Diagnostics are in source order. Advance one cursor over the exact input
	// after BOM adjustment, even when a file contains many suggestions.
	defer func() {
		cursor := sourceCursor{rest: src, line: 1, col: 1}
		for i := range diagnostics {
			d := &diagnostics[i]
			if s := d.Suggestion; s != nil {
				if cursor.matches(d.Pos, d.End, s.Expected) {
					d.Message += " (did you mean " + s.Replacement + "?)"
				} else {
					d.Suggestion = nil
				}
			}
		}
	}()
	parsed := source.WithoutBOM(src)
	if len(parsed) != len(src) {
		// Positions are rune columns. The stripped BOM occupies one rune in
		// the original first line used by editors and SARIF consumers.
		defer func() {
			for i := range diagnostics {
				if diagnostics[i].Pos.Line == 1 && diagnostics[i].Pos.Col > 0 {
					diagnostics[i].Pos.Col++
				}
				if diagnostics[i].End.Line == 1 && diagnostics[i].End.Col > 0 {
					diagnostics[i].End.Col++
				}
				if r := diagnostics[i].Related; r != nil {
					if r.Pos.Line == 1 && r.Pos.Col > 0 {
						r.Pos.Col++
					}
					if r.End.Line == 1 && r.End.Col > 0 {
						r.End.Col++
					}
				}
			}
		}()
	}
	if tab := bytes.IndexByte(parsed, '\t'); tab >= 0 && c.opts.Syntax.NoTabs {
		defer func() { diagnostics = c.withTab(diagnostics, filename, parsed, tab) }()
	}
	// Parse the file
	f, mark, err := c.parseFStrings(filename, parsed)
	if mark != 0 {
		defer func() {
			for i := range diagnostics {
				diagnostics[i].Message = escape.Unmask(diagnostics[i].Message, mark)
			}
		}()
	}
	if err != nil {
		// Parse errors are reported as diagnostics
		if serr, ok := err.(syntax.Error); ok {
			return []Diagnostic{{
				Pos:      serr.Pos,
				End:      serr.Pos,
				Severity: SeverityError,
				Code:     "parse-error",
				Message:  serr.Msg,
			}}, nil
		}
		return nil, fmt.Errorf("parsing %s: %w", filename, err)
	}

	diagnostics, err = c.checkParsedFile(f)
	return dropSilenced(diagnostics, filename, parsed), err
}

type sourceCursor struct {
	rest      []byte
	line, col int32
}

func (c *sourceCursor) matches(pos, end syntax.Position, expected string) bool {
	if !ValidRange(pos, end) || pos.Line != end.Line || int(end.Col-pos.Col) != utf8.RuneCountInString(expected) {
		return false
	}
	for len(c.rest) > 0 && (c.line < pos.Line || c.line == pos.Line && c.col < pos.Col) {
		r, n := utf8.DecodeRune(c.rest)
		c.rest = c.rest[n:]
		if r == '\r' || r == '\n' {
			if r == '\r' && len(c.rest) > 0 && c.rest[0] == '\n' {
				c.rest = c.rest[1:]
			}
			c.line++
			c.col = 1
		} else {
			c.col++
		}
	}
	return c.line == pos.Line && c.col == pos.Col && len(c.rest) >= len(expected) && string(c.rest[:len(expected)]) == expected
}

// withTab adds the finding for the first tab, at an offset in src.
func (c *Checker) withTab(diagnostics []Diagnostic, filename string, src []byte, tab int) []Diagnostic {
	pos := annotation.PositionAt(filename, src, tab)
	diagnostics = append([]Diagnostic{{
		Pos: pos, End: pos, Severity: SeverityError, Code: "rejected-syntax",
		Message: "tabs are not allowed in " + cmp.Or(c.opts.Files, "this file") + ", not even in strings and comments",
	}}, diagnostics...)
	slices.SortStableFunc(diagnostics, compareDiagnosticPos)
	return diagnostics
}

// parseFStrings parses a file that can have f-strings, or reports that it cannot.
// The mark is as in parseEscapes.
func (c *Checker) parseFStrings(filename string, src []byte) (f *annotation.File, mark byte, err error) {
	if !c.opts.FStrings {
		f, mark, err = c.parseEscapes(filename, src)
		if serr, ok := err.(syntax.Error); ok {
			// The parser reads a name and a string, and stops at the string.
			if l, ok := fstring.At(src, serr.Pos); ok {
				err = syntax.Error{Pos: syntax.MakePosition(&filename, l.Pos.Line, l.Pos.Col), Msg: "f-strings are not allowed in " + cmp.Or(c.opts.Files, "this file") + "; they are an extension, not in the Starlark spec"}
			}
		}
		return f, mark, err
	}
	file, err := fstring.Rewrite(filename, src)
	if err != nil {
		return nil, 0, err
	}
	f, mark, err = c.parseEscapes(filename, file.Src)
	if err != nil {
		return nil, mark, file.Explain(err)
	}
	for i, invalid := range f.Invalid {
		if file.IsFString(invalid.Pos) {
			f.Invalid[i].Msg = "an f-string is not allowed in a type annotation"
		}
	}
	return f, mark, file.Restore(f.File)
}

// parseEscapes parses a file that can have host-specific string escapes. If it
// had to change some for the parser, the messages need escape.Unmask with the
// mark, else that is 0.
func (c *Checker) parseEscapes(filename string, src []byte) (f *annotation.File, mark byte, err error) {
	f, err = c.parse(filename, src)
	if err == nil {
		return f, 0, nil
	}
	var rules escape.Rules
	switch c.opts.Escapes {
	case builtins.BazelEscapes:
		rules = escape.Bazel
	case builtins.Buck2Escapes:
		rules = escape.Buck2
	default:
		return f, 0, err
	}
	if masked, mark := escape.Mask(src, rules); !bytes.Equal(masked, src) {
		f, err = c.parse(filename, masked)
		return f, mark, err
	}
	return f, 0, err
}

// parse parses a file and says so if it has type annotations that it may not have.
func (c *Checker) parse(filename string, src []byte) (*annotation.File, error) {
	switch c.opts.Types {
	case builtins.ResolvedTypes:
		return annotation.Parse(c.opts.FileOptions, filename, src, syntax.RetainComments, annotation.Buck2)
	case builtins.IgnoredTypes:
		return annotation.Parse(c.opts.FileOptions, filename, src, syntax.RetainComments, annotation.Bazel)
	}
	f, err := c.opts.FileOptions.Parse(filename, src, syntax.RetainComments)
	return &annotation.File{File: f}, annotation.Refuse(filename, src, err, c.opts.Files)
}

// checkParsedFile analyzes a parsed file.
func (c *Checker) checkParsedFile(annotated *annotation.File) ([]Diagnostic, error) {
	f := annotated.File
	diagnostics, rejectedLoads := rejectedSyntax(f, c.opts.Syntax)
	for _, e := range annotated.Invalid {
		diagnostics = append(diagnostics, Diagnostic{Pos: e.Pos, End: e.Pos, Severity: SeverityError, Code: "invalid-type", Message: e.Msg})
	}

	// Run name resolution
	isPredeclared := func(name string) bool {
		// "cast" is a keyword of Bazel's type syntax: cast(T, x) is x.
		return c.opts.Predeclared[name] || c.opts.Types == builtins.IgnoredTypes && name == "cast"
	}
	isUniversal := func(name string) bool { return c.opts.Universal[name] }

	if err := resolve.File(f, isPredeclared, isUniversal); err != nil {
		// Only unbound-name errors may be softened by the host environment.
		if errList, ok := err.(resolve.ErrorList); ok {
			unbound := unboundNames(f)
			ignored := c.ignoredNames(annotated.Types)
			var hints hints
			var candidates []string // computed once, on the first unbound name
			for _, e := range errList {
				if rejectedLoads[e.Pos] {
					continue // the enclosing statement is already reported
				}
				if ignored[e.Pos] {
					continue
				}
				if c.opts.RebindGlobals && strings.HasPrefix(e.Msg, "cannot reassign ") {
					continue // the resolver goes on with the first binding
				}
				d := Diagnostic{
					Pos:      e.Pos,
					End:      e.Pos,
					Severity: SeverityError,
					Code:     "resolve-error",
					// "declared at" names this file again, perhaps with its directories.
					Message: strings.Replace(e.Msg, " declared at "+e.Pos.Filename()+":", " declared at ", 1),
				}
				if u, ok := unbound[e.Pos]; ok && isUndefinedNameError(e.Msg, u.name) {
					d.Code = "undefined"
					d.Unbound = u.name
					d.End = u.end
					if candidates == nil {
						candidates = c.knownNames(f)
					}
					d.Message = "undefined: " + u.name
					local := resolverHint(e.Msg, u.name)
					if local != "" && !u.scope.contains(local) {
						local = ""
					}
					if hint := hints.nearest(u.name, candidates, local); hint != "" {
						d.Suggestion = &Suggestion{Expected: u.name, Replacement: hint, Applicability: "review"}
					}
					if c.mayBeHostName(u) {
						d.Severity = SeverityWarning
						d.Code = "unknown-name"
					}
				}
				diagnostics = append(diagnostics, d)
			}
		} else {
			return nil, fmt.Errorf("resolving: %w", err)
		}
	}

	if c.opts.Types == builtins.ResolvedTypes {
		diagnostics = append(diagnostics, localTypes(f, annotated.Types)...)
	}

	// With GlobalReassign the resolver accepts a name bound twice, but Bazel
	// still rejects a single load statement that binds one name twice.
	if c.opts.FileOptions.GlobalReassign {
		diagnostics = append(diagnostics, duplicateLoadNames(f)...)
	}

	if c.isBazelDialect(f) && !c.opts.GuessedHost {
		diagnostics = append(diagnostics, loadsOfOtherFiles(f, rejectedLoads)...)
	}
	diagnostics = append(diagnostics, c.duplicateDictKeys(f)...)
	diagnostics = append(diagnostics, c.unknownMembers(f)...)
	diagnostics = append(diagnostics, c.checkBazelContracts(f)...)
	diagnostics = append(diagnostics, c.checkLocalCalls(f)...)
	diagnostics = append(diagnostics, c.checkFormatStrings(f)...)
	diagnostics = append(diagnostics, c.checkStaticBugs(f)...)

	// Check for unused bindings
	if c.opts.ReportUnused {
		unused := c.findUnusedBindings(f)
		diagnostics = append(diagnostics, unused...)
	}

	// Each check reports a position from a map at most once. A stable sort then makes the
	// order the same in each run, also if two checks report the same position.
	slices.SortStableFunc(diagnostics, compareDiagnosticPos)

	return diagnostics, nil
}

func compareDiagnosticPos(a, b Diagnostic) int {
	return cmp.Or(
		cmp.Compare(a.Pos.Line, b.Pos.Line),
		cmp.Compare(a.Pos.Col, b.Pos.Col),
	)
}

// ignoredNames returns the positions of the names in types that the host does not
// look at.
func (c *Checker) ignoredNames(types []syntax.Expr) map[syntax.Position]bool {
	if c.opts.Types != builtins.IgnoredTypes {
		return nil
	}
	ignored := make(map[syntax.Position]bool)
	for _, typ := range types {
		syntax.Walk(typ, func(n syntax.Node) bool {
			if id, ok := n.(*syntax.Ident); ok {
				ignored[id.NamePos] = true
			}
			return true
		})
	}
	return ignored
}

// localTypes reports the names in types that a function binds. A host evaluates a
// type when it compiles the function, so only the names of the module exist.
func localTypes(f *syntax.File, types []syntax.Expr) []Diagnostic {
	if len(types) == 0 {
		return nil
	}
	loaded := make(map[*syntax.Ident]bool)
	for _, stmt := range f.Stmts {
		if load, ok := stmt.(*syntax.LoadStmt); ok {
			for _, id := range load.To {
				loaded[id] = true
			}
		}
	}
	var diagnostics []Diagnostic
	for _, typ := range types {
		syntax.Walk(typ, func(n syntax.Node) bool {
			id, ok := n.(*syntax.Ident)
			if !ok {
				return true
			}
			b, ok := id.Binding.(*resolve.Binding)
			if !ok || loaded[b.First] {
				return true
			}
			switch b.Scope {
			case resolve.Local, resolve.Cell, resolve.Free:
				_, end := id.Span()
				diagnostics = append(diagnostics, Diagnostic{
					Pos: id.NamePos, End: end, Severity: SeverityError, Code: "invalid-type",
					Message: fmt.Sprintf("the local variable %q cannot be used in a type annotation", id.Name),
				})
			}
			return true
		})
	}
	return diagnostics
}

// duplicateLoadNames reports each name that one load statement binds more
// than once, at the position of the later binding.
func duplicateLoadNames(f *syntax.File) []Diagnostic {
	var diagnostics []Diagnostic
	syntax.Walk(f, func(n syntax.Node) bool {
		load, ok := n.(*syntax.LoadStmt)
		if !ok {
			return true
		}
		seen := make(map[string]bool, len(load.To))
		for i, id := range load.To {
			if load.From[i].Name == "" {
				continue // the resolver reports an empty name
			}
			if seen[id.Name] {
				_, end := id.Span()
				diagnostics = append(diagnostics, Diagnostic{
					Pos:      id.NamePos,
					End:      end,
					Severity: SeverityError,
					Code:     "resolve-error",
					Message:  "cannot reassign top-level " + id.Name,
				})
			}
			seen[id.Name] = true
		}
		return true
	})
	return diagnostics
}

// unboundUse is a use of a name the resolver could not bind.
type unboundUse struct {
	scope  *nameScope
	name   string
	end    syntax.Position
	called bool // the use is a callee evaluated outside a function body
}

// Resolver hints can include cached failed lookups. Check the suggested
// local against declarations in the use's lexical scopes, never a sibling's.
type nameScope struct {
	parent *nameScope
	names  map[string]bool
}

func (s *nameScope) contains(name string) bool {
	for ; s != nil; s = s.parent {
		if s.names[name] {
			return true
		}
	}
	return false
}

// unboundNames indexes unresolved uses and their scopes in one walk.
// Retaining the scope also sees declarations later in the same block.
func unboundNames(f *syntax.File) map[syntax.Position]unboundUse {
	callees := topLevelCallees(f)
	uses := make(map[syntax.Position]unboundUse)
	var walk func(*nameScope, syntax.Node)
	function := func(outer *nameScope, params []syntax.Expr) *nameScope {
		body := &nameScope{parent: outer}
		for _, param := range params {
			if p, ok := param.(*syntax.BinaryExpr); ok {
				walk(outer, p.Y) // defaults run before entering the function
				param = p.X
			}
			walk(body, param)
		}
		return body
	}
	walk = func(scope *nameScope, node syntax.Node) {
		syntax.Walk(node, func(n syntax.Node) bool {
			switch n := n.(type) {
			case *syntax.DefStmt:
				walk(scope, n.Name)
				body := function(scope, n.Params)
				if n.ReturnType != nil {
					walk(scope, n.ReturnType)
				}
				for _, stmt := range n.Body {
					walk(body, stmt)
				}
				return false
			case *syntax.LambdaExpr:
				walk(function(scope, n.Params), n.Body)
				return false
			case *syntax.Comprehension:
				// Only the first iterable belongs to the enclosing scope.
				first := n.Clauses[0].(*syntax.ForClause)
				walk(scope, first.X)
				inner := &nameScope{parent: scope}
				walk(inner, first.Vars)
				for _, clause := range n.Clauses[1:] {
					walk(inner, clause)
				}
				walk(inner, n.Body)
				return false
			case *syntax.Ident:
				b, ok := n.Binding.(*resolve.Binding)
				if !ok {
					break
				}
				if b.Scope == resolve.Undefined {
					_, end := n.Span()
					uses[n.NamePos] = unboundUse{scope: scope, name: n.Name, end: end, called: callees[n]}
				} else if b.First == n && (b.Scope == resolve.Local || b.Scope == resolve.Cell) {
					if scope.names == nil {
						scope.names = make(map[string]bool)
					}
					scope.names[n.Name] = true
				}
			}
			return true
		})
	}
	walk(&nameScope{}, f)
	return uses
}

// topLevelCallees finds calls that may invoke host-supplied rules. Function
// bodies are excluded, but default expressions are evaluated at definition time.
func topLevelCallees(f *syntax.File) map[*syntax.Ident]bool {
	callees := make(map[*syntax.Ident]bool)
	var visit func(syntax.Node) bool
	visit = func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.DefStmt:
			for _, param := range n.Params {
				syntax.Walk(param, visit)
			}
			if n.ReturnType != nil {
				syntax.Walk(n.ReturnType, visit)
			}
			return false
		case *syntax.LambdaExpr:
			for _, param := range n.Params {
				syntax.Walk(param, visit)
			}
			return false
		case *syntax.CallExpr:
			fn := n.Fn
			for {
				p, ok := fn.(*syntax.ParenExpr)
				if !ok {
					break
				}
				fn = p.X
			}
			if id, ok := fn.(*syntax.Ident); ok {
				callees[id] = true
			}

		}
		return true
	}
	syntax.Walk(f, visit)
	return callees
}

// mayBeHostName reports whether an unbound use may be a name the host binds
// but the options do not list.
func (c *Checker) mayBeHostName(u unboundUse) bool {
	switch c.opts.Openness {
	case builtins.Open:
		return true
	case builtins.OpenCallees:
		return u.called
	default:
		return false
	}
}

// knownNames returns the sorted names a misspelt name may have meant: the
// predeclared and universal names and the file's globals.
func (c *Checker) knownNames(f *syntax.File) []string {
	seen := make(map[string]bool, len(c.opts.Predeclared)+len(c.opts.Universal))
	for _, names := range []map[string]bool{c.opts.Predeclared, c.opts.Universal} {
		for name, enabled := range names {
			if enabled {
				seen[name] = true
			}
		}
	}
	for _, b := range f.Module.(*resolve.Module).Globals {
		seen[b.First.Name] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// resolverHint extracts an unverified candidate from an undefined-name error.
func resolverHint(msg, name string) string {
	rest, _ := strings.CutPrefix(msg, "undefined: "+name)
	hint, ok := strings.CutPrefix(rest, " (did you mean ")
	if !ok {
		return ""
	}
	return strings.TrimSuffix(hint, "?)")
}

// maxHintWork bounds the work for suggestions in a file, in pairs of letters that are
// compared. It is enough for the names of Bazel and a thousand mistakes.
const maxHintWork = 100_000_000

// hints counts the work for the suggestions in a file.
type hints struct {
	work      int
	candidate []rune // memory that the next candidate uses again
	row       []int  // the same, for editDistance
}

// nearest returns the candidate closest to name, ignoring case and
// underscores, if it is within half of name's length in edits. Ties go to
// the first candidate, so sorted candidates give a deterministic answer.
// Suggestions two or more edits away must also share the first letter.
//
// Long lists of long names would take minutes for a file with many mistakes, so after
// maxHintWork there are no more suggestions.
func (h *hints) nearest(name string, candidates []string, more ...string) string {
	x := appendFolded(nil, name)
	best, bestD := "", (len(x)+1)/2
	for _, list := range [][]string{candidates, more} {
		for _, c := range list {
			if c == "" || c == name {
				continue
			}
			if h.work += (len(x) + 1) * (len(c) + 1); h.work > maxHintWork {
				return ""
			}
			h.candidate = appendFolded(h.candidate[:0], c)
			limit := bestD
			if len(x) == 0 || len(h.candidate) == 0 || x[0] != h.candidate[0] {
				limit = min(limit, 2)
			}
			if d := h.editDistance(x, h.candidate, limit); d < limit {
				best, bestD = c, d
			}
		}
	}
	return best
}

// appendFolded appends the letters of s that count for a suggestion.
func appendFolded(to []rune, s string) []rune {
	for _, r := range s {
		if r != '_' {
			to = append(to, unicode.ToLower(r))
		}
	}
	return to
}

// editDistance is the Levenshtein distance between a and b if it is less than limit, and
// otherwise some number that is not.
func (h *hints) editDistance(a, b []rune, limit int) int {
	// Each letter that one has more than the other is an edit.
	if d := max(len(a)-len(b), len(b)-len(a)); d >= limit {
		return d
	}
	row := slices.Grow(h.row[:0], len(b)+1)[:len(b)+1]
	h.row = row
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		least := i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			prev, row[j] = row[j], min(row[j]+1, row[j-1]+1, prev+cost)
			least = min(least, row[j])
		}
		if least >= limit {
			return least // later rows only add edits
		}
	}
	return row[len(b)]
}

// isUndefinedNameError reports whether a resolver message is the
// "undefined: name" error, with or without a "did you mean" hint.
func isUndefinedNameError(msg, name string) bool {
	rest, ok := strings.CutPrefix(msg, "undefined: "+name)
	return ok && (rest == "" || strings.HasPrefix(rest, " ("))
}

// findUnusedBindings walks the AST to find unused variable bindings.
func (c *Checker) findUnusedBindings(f *syntax.File) []Diagnostic {
	var diagnostics []Diagnostic

	// Track all bindings and their usage
	bindings := make(map[*syntax.Ident]bool) // ident -> used
	uses := make(map[string][]*syntax.Ident) // name -> all uses

	// Function parameters and loop variables are intentionally not reported:
	// parameters are part of a function's signature and loop variables are
	// often only needed for iteration.
	skip := make(map[*syntax.Ident]bool)
	markIdents := func(root syntax.Node) {
		if root == nil {
			return
		}
		syntax.Walk(root, func(n syntax.Node) bool {
			if id, ok := n.(*syntax.Ident); ok {
				skip[id] = true
			}
			return true
		})
	}
	markParams := func(params []syntax.Expr) {
		for _, p := range params {
			switch p := p.(type) {
			case *syntax.Ident:
				skip[p] = true
			case *syntax.UnaryExpr: // *args, **kwargs
				markIdents(p.X)
			case *syntax.BinaryExpr: // name=default
				if id, ok := p.X.(*syntax.Ident); ok {
					skip[id] = true
				}
			}
		}
	}
	// Identifiers that only write a variable (plain "=" targets and loop
	// variables). Rebinding is not a read of the earlier value.
	stores := make(map[*syntax.Ident]bool)
	loads := make(map[*syntax.Ident]bool)
	var markStores func(e syntax.Expr)
	markStores = func(e syntax.Expr) {
		switch e := e.(type) {
		case *syntax.Ident:
			stores[e] = true
		case *syntax.ParenExpr:
			markStores(e.X)
		case *syntax.TupleExpr:
			for _, x := range e.List {
				markStores(x)
			}
		case *syntax.ListExpr:
			for _, x := range e.List {
				markStores(x)
			}
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.AssignStmt:
			// Augmented assignment ("x += 1") reads x first, so only "=".
			if n.Op == syntax.EQ {
				markStores(n.LHS)
			}
		case *syntax.DefStmt:
			stores[n.Name] = true
			markParams(n.Params)
		case *syntax.LoadStmt:
			for _, id := range n.To {
				loads[id] = true
			}
		case *syntax.LambdaExpr:
			markParams(n.Params)
		case *syntax.ForStmt:
			markIdents(n.Vars)
			markStores(n.Vars)
		case *syntax.ForClause:
			markIdents(n.Vars)
			markStores(n.Vars)
		}
		return true
	})

	// First pass: collect all binding sites and uses
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Ident:
			if n.Binding == nil {
				return true
			}
			b, ok := n.Binding.(*resolve.Binding)
			if !ok {
				return true
			}
			// Only track local variables for unused detection
			// Global/module-level bindings may be exported, so don't warn
			switch b.Scope {
			case resolve.Local, resolve.Cell:
				if b.First == n {
					// This is a binding site
					if !skip[n] {
						bindings[n] = false
					}
				} else if !stores[n] && !(c.opts.RebindGlobals && loads[n]) {
					// This is a use (a plain store or a valid second load is not)
					uses[n.Name] = append(uses[n.Name], n)
				}
			case resolve.Free:
				// A use of a variable captured from an enclosing function;
				// b.First is the defining identifier in the outer scope.
				uses[n.Name] = append(uses[n.Name], n)
			case resolve.Global:
				// Track uses but don't warn on unused globals, except a
				// loaded symbol: with LoadBindsGlobally a load binds a global
				// name, and an unused load is still dead code.
				switch {
				case b.First == n:
					if loads[n] && !skip[n] {
						bindings[n] = false
					}
				case !stores[n] && !loads[n]:
					// A rebinding is not a use of the earlier value.
					uses[n.Name] = append(uses[n.Name], n)
				}
			}
		}
		return true
	})

	// Mark bindings that are used
	for _, useList := range uses {
		for _, use := range useList {
			if use.Binding == nil {
				continue
			}
			b, ok := use.Binding.(*resolve.Binding)
			if !ok || b.First == nil {
				continue
			}
			bindings[b.First] = true
		}
	}

	if c.opts.RebindGlobals {
		for load := range loads {
			if !skip[load] && replacedUnread(f, load, stores, loads) {
				bindings[load] = false
			}
		}
	}

	// Report unused bindings
	for ident, used := range bindings {
		if !used && !isUnderscore(ident.Name) {
			_, end := ident.Span()
			message := fmt.Sprintf("local variable %q is assigned but never used", ident.Name)
			if loads[ident] {
				message = fmt.Sprintf("loaded symbol %q is never used", ident.Name)
			}
			diagnostics = append(diagnostics, Diagnostic{Pos: ident.NamePos, End: end, Severity: SeverityWarning, Code: "unused", Message: message})
		}
	}

	return diagnostics
}

// replacedUnread reports whether a statement of f that always runs binds the name
// of load again before anything can read it. Only hosts with RebindGlobals allow
// that. A function that stands behind the statement cannot run before it, so the
// order in the file decides.
func replacedUnread(f *syntax.File, load *syntax.Ident, stores, loads map[*syntax.Ident]bool) bool {
	var end syntax.Position
	for _, stmt := range f.Stmts {
		var targets []syntax.Node
		switch stmt := stmt.(type) {
		case *syntax.AssignStmt:
			targets = []syntax.Node{stmt.LHS}
		case *syntax.DefStmt:
			targets = []syntax.Node{stmt.Name}
		case *syntax.LoadStmt:
			for _, id := range stmt.To {
				targets = append(targets, id)
			}
		}
		for _, target := range targets {
			syntax.Walk(target, func(n syntax.Node) bool {
				id, ok := n.(*syntax.Ident)
				if ok && id.Name == load.Name && (stores[id] || loads[id]) && before(load.NamePos, id.NamePos) {
					_, end = stmt.Span()
				}
				return true
			})
		}
		if end.IsValid() {
			break
		}
	}
	if !end.IsValid() {
		return false
	}
	binding, _ := load.Binding.(*resolve.Binding)
	read := binding == nil
	syntax.Walk(f, func(n syntax.Node) bool {
		if id, ok := n.(*syntax.Ident); ok && !stores[id] && !loads[id] && before(id.NamePos, end) {
			b, ok := id.Binding.(*resolve.Binding)
			read = read || ok && b.First == binding.First
		}
		return !read
	})
	return !read
}

func before(a, b syntax.Position) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
}

// isUnderscore returns true if the name is "_" or starts with "_" (convention for unused).
func isUnderscore(name string) bool {
	return name == "_" || (len(name) > 1 && name[0] == '_')
}
