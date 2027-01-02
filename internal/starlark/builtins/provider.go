// Package builtins provides interfaces and types for Starlark builtin definitions.
package builtins

import (
	"errors"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Signature represents a function or method signature.
type Signature struct {
	// Name is the function or method name.
	Name string `json:"name"`

	// Doc is the documentation string.
	Doc string `json:"doc,omitempty"`

	// Params lists the function parameters.
	Params []Param `json:"params,omitempty"`

	// ReturnType is the return type as a string (e.g., "str", "list[int]").
	ReturnType string `json:"return_type,omitempty"`

	// Deprecated contains a deprecation message if this function is deprecated.
	Deprecated string `json:"deprecated,omitempty"`
}

// Param represents a function parameter.
type Param struct {
	// Name is the parameter name.
	Name string `json:"name"`

	// Type is the parameter type as a string (e.g., "str", "int | None").
	Type string `json:"type,omitempty"`

	// Default is the default value as a string representation.
	Default string `json:"default,omitempty"`

	// Required is true if this parameter must be provided.
	Required bool `json:"required,omitempty"`

	// Variadic is true if this is a *args parameter.
	Variadic bool `json:"variadic,omitempty"`

	// KWArgs is true if this is a **kwargs parameter.
	KWArgs bool `json:"kwargs,omitempty"`

	// Deprecated says what to do instead, if passing this argument is deprecated.
	Deprecated string `json:"deprecated,omitempty"`
}

// TypeDef represents a type definition (struct, provider, etc.).
type TypeDef struct {
	// Name is the type name.
	Name string `json:"name"`

	// Doc is the documentation string.
	Doc string `json:"doc,omitempty"`

	// Fields lists the type's fields.
	Fields []Field `json:"fields,omitempty"`

	// Methods lists the type's methods.
	Methods []Signature `json:"methods,omitempty"`
}

// Field represents a struct or provider field.
type Field struct {
	// Name is the field name.
	Name string `json:"name"`

	// Type is the field type as a string.
	Type string `json:"type,omitempty"`

	// Doc is the documentation string.
	Doc string `json:"doc,omitempty"`
}

// Builtins contains all builtin definitions for a dialect and file kind.
type Builtins struct {
	// Functions lists builtin functions.
	Functions []Signature `json:"functions,omitempty"`

	// Types lists builtin type definitions.
	Types []TypeDef `json:"types,omitempty"`

	// Globals lists global variables/constants.
	Globals []Field `json:"globals,omitempty"`
}

// Merge combines another Builtins into this one.
func (b *Builtins) Merge(other Builtins) {
	b.Functions = append(b.Functions, other.Functions...)
	b.Types = append(b.Types, other.Types...)
	b.Globals = append(b.Globals, other.Globals...)
}

// Clone returns an independent copy, including nested mutable slices.
func (b Builtins) Clone() Builtins {
	c := b
	c.Functions = slices.Clone(b.Functions)
	for i := range c.Functions {
		c.Functions[i].Params = slices.Clone(b.Functions[i].Params)
	}
	c.Types = slices.Clone(b.Types)
	for i := range c.Types {
		c.Types[i].Fields = slices.Clone(b.Types[i].Fields)
		c.Types[i].Methods = slices.Clone(b.Types[i].Methods)
		for j := range c.Types[i].Methods {
			c.Types[i].Methods[j].Params = slices.Clone(b.Types[i].Methods[j].Params)
		}
	}
	c.Globals = slices.Clone(b.Globals)
	return c
}

// Provider supplies builtin definitions for dialects.
type Provider interface {
	// Builtins returns builtin definitions for a dialect and file kind.
	// Returns an error if the dialect or file kind is not supported.
	Builtins(dialect string, kind filekind.Kind) (Builtins, error)

	// SupportedDialects returns the dialects this provider knows about.
	SupportedDialects() []string
}

// ProjectProvider can scope a provider to the directory of a project marker.
// The returned provider must leave the shared provider unchanged.
type ProjectProvider interface {
	ForProject(root string) Provider
}

// HoverFallback is an optional provider capability for documentation that
// should only be consulted after a successful lookup has no matching name.
// These declarations do not participate in completion or signature help.
type HoverFallback interface {
	HoverFallback(dialect string, kind filekind.Kind, name string) Builtins
}

// ProviderFunc is a function type that implements Provider.
type ProviderFunc func(dialect string, kind filekind.Kind) (Builtins, error)

// Builtins implements the Provider interface.
func (f ProviderFunc) Builtins(dialect string, kind filekind.Kind) (Builtins, error) {
	return f(dialect, kind)
}

// SupportedDialects returns an empty slice for ProviderFunc.
func (f ProviderFunc) SupportedDialects() []string {
	return nil
}

// ChainProvider chains multiple providers.
type ChainProvider struct {
	providers []Provider
}

// NewChainProvider creates a provider that merges results from all providers.
func NewChainProvider(providers ...Provider) *ChainProvider {
	return &ChainProvider{providers: providers}
}

// Builtins merges builtins from all providers.
func (c *ChainProvider) Builtins(dialect string, kind filekind.Kind) (Builtins, error) {
	var result Builtins
	var failures []error
	succeeded := false
	for _, p := range c.providers {
		b, err := p.Builtins(dialect, kind)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		succeeded = true
		result.Merge(b)
	}
	if !succeeded && len(failures) > 0 {
		return Builtins{}, errors.Join(failures...)
	}
	return result, nil
}

// SupportedDialects returns all dialects from all providers.
func (c *ChainProvider) SupportedDialects() []string {
	seen := make(map[string]bool)
	var result []string
	for _, p := range c.providers {
		for _, d := range p.SupportedDialects() {
			if !seen[d] {
				seen[d] = true
				result = append(result, d)
			}
		}
	}
	return result
}

// SemanticRules describes host-specific highlights. The zero value uses
// standard Starlark. Callers treat both slices as read-only.
type SemanticRules struct {
	LabelPrefixes []string
	Namespaces    []string
}

// SemanticProvider optionally supplies highlighting rules for a document.
type SemanticProvider interface {
	SemanticRules(dialect string, kind filekind.Kind) SemanticRules
}

// ProviderFactory describes a predeclared function that creates a constructor.
// Fields names its dictionary of field descriptions. Doc names an optional
// documentation argument. Other arguments may change construction semantics.
// An empty Name disables this inference.
type ProviderFactory struct {
	Name, Fields, Doc string
}

// RuleFactory describes a builtin that returns a callable rule. Attributes
// maps public keyword names to calls on Module. An empty Name disables it.
type RuleFactory struct {
	Name, Implementation, Attributes string
	Module, PrivatePrefix            string
	// Options names additional declaration arguments that preserve explicit attributes.
	Options []string
}

// LiteralMethods lists the methods available on each literal type.
// Callers treat the slices as read-only. Empty means no known methods.
type LiteralMethods struct {
	String, List, Dict []string
}

// Environment lists the names a host binds before a file runs, in addition
// to the core Starlark universe. Unlike [Builtins], which documents what a
// file may call, an environment must name every binding it knows, documented
// or not, because a checker reports any other name as undefined.
type Environment struct {
	// StandardRange confirms the host supplies the core range function.
	StandardRange bool
	// Names are the predeclared names. Callers treat the slice as read-only.
	Names []string
	// Signatures describes predeclared functions with complete, stable
	// argument lists. A name alone makes no promises about arguments.
	Signatures map[string]Signature
	// StructConstructor names a predeclared function whose keyword arguments
	// become fields. Empty when the host has no such constructor.
	StructConstructor string
	ProviderFactory   ProviderFactory
	RuleFactory       RuleFactory
	LiteralMethods    LiteralMethods

	// OpaqueConstructors names predeclared functions whose result has no elements
	// and no operators, so that a loop over it or a sum of two fails. The type of
	// the result has the name of the function.
	OpaqueConstructors []string

	// GlobalReassign permits rebinding a top-level name, including a name
	// that a load statement bound. Bazel parses BUILD and WORKSPACE files
	// with allowToplevelRebinding(true).
	GlobalReassign bool

	// RebindGlobals permits rebinding a top-level name too, with any statement and
	// also within one load. Unlike GlobalReassign, it does not change what a name
	// means: a use sees every binding of the file, also a later one. Extension of
	// starlark-rust, not in the Starlark spec: see collect_assign_ident in
	// starlark-rust/starlark/src/eval/compiler/scope.rs of facebook/buck2 at
	// 588f3e828a606321a670492562b4f4c7697f2201.
	RebindGlobals bool

	// TopLevelControl permits if and for statements outside functions, as in
	// Buck2's .bzl files. Extension, not in the Starlark spec; starlark-go and
	// starlark-rust have it by option. SyntaxRules.NoControl is for hosts that
	// report them in their own words.
	TopLevelControl bool

	// LoadBindsGlobally makes a load statement bind a global name, as in
	// Bazel's BUILD and WORKSPACE files (loadBindsGlobally(true)), instead
	// of a file-local one.
	LoadBindsGlobally bool

	// While permits while statements. Extension, not in the Starlark spec; starlark-go
	// has it by option, off by default
	// (https://pkg.go.dev/go.starlark.net/syntax#FileOptions).
	While bool

	// Namespaces describes the members of names that are values, such as os. A name
	// without an entry can have any member. Callers treat it as read-only.
	Namespaces map[string]*Namespace

	// Openness says whether the host can bind names that Names does not
	// list, such as Bazel native rules, which change between versions and
	// with flags. Such a name cannot be called undefined with certainty.
	Openness Openness

	// MissingCore are core names of go.starlark.net that the host does not
	// bind. Callers treat the slice as read-only.
	MissingCore []string

	// Escapes says which host-specific escapes string literals may have beyond
	// what go.starlark.net accepts. See package escape.
	Escapes EscapeSyntax

	// FStrings accepts f-strings such as f"{name}.o". Extension, not in the
	// Starlark spec: proposed in https://github.com/bazelbuild/starlark/pull/365;
	// starlark-rust has it by option. See package fstring.
	FStrings bool

	// Syntax lists constructs the host rejects in this kind of file.
	Syntax SyntaxRules

	// Types says which type annotations the host accepts. go.starlark.net
	// rejects them.
	Types TypeSyntax

	// TypeNames are predeclared names that stand for a type in an annotation. A value
	// of one fits no other of them and no type of the language, so a name that takes
	// several is not in the list. Callers treat the slice as read-only.
	TypeNames []string
}

// EscapeSyntax says which extra escapes in string literals a host accepts
// beyond go.starlark.net. See package escape.
type EscapeSyntax int

const (
	// StandardEscapes accepts only the escapes of go.starlark.net.
	StandardEscapes EscapeSyntax = iota
	// BazelEscapes also accepts non-ASCII octal escapes "\200" to "\377" in
	// string literals.
	BazelEscapes
	// Buck2Escapes also accepts non-ASCII hex escapes "\x80" to "\xff" in
	// string literals and unknown escapes such as "\d" in strings and bytes.
	Buck2Escapes
)

// TypeSyntax says which type annotations, such as "x: int", a host accepts. Extension,
// not in the Starlark spec: see package annotation.
type TypeSyntax int

const (
	// NoTypes accepts none.
	NoTypes TypeSyntax = iota
	// ResolvedTypes accepts types whose names exist, as Buck2 does.
	ResolvedTypes
	// IgnoredTypes accepts any expression as a type and does not look at it, as
	// Bazel does by default.
	IgnoredTypes
)

// Namespace lists the members of a value. A member whose own members are not known has
// the value nil. Namespaces can lead back to themselves.
type Namespace struct {
	Members    map[string]*Namespace
	Signatures map[string]Signature // of the members that are functions with known arguments
	Open       bool                 // it has members that are not listed
}

// SyntaxRules lists constructs that go.starlark.net accepts but a host
// rejects in some kind of file. The zero value rejects nothing.
type SyntaxRules struct {
	// Files names the kind of file in messages, such as "BUILD files".
	Files string

	// NoControl rejects top-level if and for statements. The resolver rejects
	// them in other files unless its own options allow them.
	NoControl bool

	// NoFunctions rejects def statements and lambda expressions.
	NoFunctions bool

	// NoDef rejects def statements only, and NoKeywordOnly a bare * among
	// parameters. The Starlark spec has both constructs; Buck2 switches them off
	// in BUCK and PACKAGE files: enable_def and enable_keyword_only_arguments in
	// app/buck2_interpreter/src/file_type.rs of facebook/buck2 at
	// 588f3e828a606321a670492562b4f4c7697f2201.
	NoDef         bool
	NoKeywordOnly bool

	// NoStarArgs rejects *args and **kwargs in calls. LiteralStarStarArgs
	// makes an exception for ** before a dict literal.
	NoStarArgs          bool
	LiteralStarStarArgs bool

	// NoLoad rejects load statements. LoadsFirst rejects one that follows a
	// statement other than a load or a bare string.
	NoLoad     bool
	LoadsFirst bool

	// NoBytes rejects bytes literals such as b"abc".
	NoBytes bool

	// NoTabs rejects a tab anywhere in the file. The Starlark spec has tabs as
	// white space inside brackets; Buck2 refuses them: see parse in
	// app/buck2_interpreter_for_build/src/interpreter/interpreter_for_dir.rs of
	// facebook/buck2 at 588f3e828a606321a670492562b4f4c7697f2201.
	NoTabs bool

	// ReservesAssert says that assert is a keyword and never a name, as the Starlark
	// spec has it. go.starlark.net accepts it as a name, so that test frameworks can
	// bind it.
	ReservesAssert bool
}

// Openness says which names outside an [Environment]'s list its host may
// still bind.
type Openness int

const (
	// Closed means the list is complete: any other name is undefined.
	Closed Openness = iota
	// OpenCallees means the host may bind more functions that files only
	// call, such as the rules of a BUILD file. Any other use of a name
	// outside the list is undefined.
	OpenCallees
	// Open means the host may bind more names of any kind, such as the
	// providers and modules of a Bazel .bzl file.
	Open
)

// EnvironmentProvider optionally reports the predeclared environment of a
// file. It returns false when it does not know the dialect and file kind;
// callers then check the file as plain Starlark rather than accept any name.
type EnvironmentProvider interface {
	Environment(dialect string, kind filekind.Kind) (Environment, bool)
}

// BazelRuleFactoryProvider explicitly confirms that the predeclared rule
// binding has Bazel's rule-constructor semantics for the given environment.
type BazelRuleFactoryProvider interface {
	BazelRuleFactory(dialect string, kind filekind.Kind) bool
}

// ModuleProvider optionally supplies predeclared modules for a document.
// Completion offers each module name and, after a dot, its methods as
// functions and its fields as constants. Without this capability no modules
// are offered. Callers treat the result as read-only.
type ModuleProvider interface {
	Modules(dialect string, kind filekind.Kind) []TypeDef
}

// RepositoryProvider optionally names the files that mark a repository root.
// A label such as //pkg:file is relative to the nearest directory, at or above
// the importing file, that holds one of them. Without this capability such
// labels are relative to the workspace root. Callers treat the result as
// read-only.
type RepositoryProvider interface {
	RepositoryMarkers(dialect string) []string
}

// MappedLoadProvider optionally resolves explicit repository-qualified loads
// for navigation. The importing file and workspace folder are absolute paths.
// The returned lookup is scoped to one request. It yields an absolute candidate
// or an empty string. A nil lookup means there is no mapping for this file.
type MappedLoadProvider interface {
	MappedLoads(dialect, workspace, from string) func(module string) string
}

// CellLoadProvider optionally resolves all loads of a file for checks. Unlike
// MappedLoadProvider it includes those of the same cell and package. The result
// need not exist. It is empty if the configuration does not settle it.
type CellLoadProvider interface {
	CellLoads(dialect, workspace, from string) func(module string) string
}

// ImplicitSourceProvider locates the source to check before builtins.
// An empty path with known=true means there is no implicit source.
// Unknown configuration must suppress fallback.
type ImplicitSourceProvider interface {
	ImplicitSource(dialect, workspace, from, name string) (path string, known bool)
}

// NativeProvider supplies one immutable catalog for the server lifetime.
// Only opt a file into it when these exact signatures apply. A virtual
// document URI carries no workspace or invocation identity.
type NativeProvider interface {
	NativeCatalog() (origin string, functions []Signature)
	// DynamicExporter names the function that can add exports that are
	// invisible to a declaration scan. Return "" if there is none.
	DynamicExporter() string
	UsesNativeCatalog(dialect string, kind filekind.Kind) bool
}

// TargetRuleProvider identifies predeclared calls that can declare a target
// in this file. The returned environment lists only these rules and describes
// how the host binds them. The editor excludes shadowed names. A provider can
// decline by returning no rules. Workspace is empty outside an editor root.
type TargetRuleProvider interface {
	TargetRules(dialect string, kind filekind.Kind, workspace, path string) (rules Environment, keyword string)
}

// TargetProvider optionally maps a literal to an ordered list of absolute
// package files and a named source call. An empty list declines navigation.
// The editor selects the first available file, including open documents.
// With an empty keyword and value, that file is the destination itself, as for
// the label of a source file.
type TargetProvider interface {
	TargetFiles(dialect, workspace, from, literal string) (paths []string, keyword, value string)
}

// PackageProvider optionally names the files that mark a package. A label such
// as :file is relative to the nearest directory, at or above the importing file
// and inside its repository, that holds one of them, or else to the directory
// of that file. Without this capability the names are those of plain Starlark.
// Callers treat the result as read-only.
type PackageProvider interface {
	PackageFiles(dialect string) []string
}

// Describe names the files of a dialect and kind in a message.
func (e Environment) Describe(dialect string, kind filekind.Kind) string {
	where := "the " + dialect + " dialect"
	switch {
	case e.Syntax.Files != "":
		return e.Syntax.Files + " of " + where
	case kind.IsTopLevel():
		return kind.String() + " files of " + where
	}
	return where
}
