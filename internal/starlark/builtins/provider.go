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

// Environment lists the names a host binds before a file runs, in addition
// to the core Starlark universe. Unlike [Builtins], which documents what a
// file may call, an environment must name every binding it knows, documented
// or not, because a checker reports any other name as undefined.
type Environment struct {
	// Names are the predeclared names. Callers treat the slice as read-only.
	Names []string

	// TopLevelControl permits top-level control-flow statements in this host.
	TopLevelControl bool

	// GlobalReassign permits rebinding a top-level name, including a name
	// that a load statement bound. Bazel parses BUILD and WORKSPACE files
	// with allowToplevelRebinding(true).
	GlobalReassign bool

	// LoadBindsGlobally makes a load statement bind a global name, as in
	// Bazel's BUILD and WORKSPACE files (loadBindsGlobally(true)), instead
	// of a file-local one.
	LoadBindsGlobally bool

	// Openness says whether the host can bind names that Names does not
	// list, such as Bazel native rules, which change between versions and
	// with flags. Such a name cannot be called undefined with certainty.
	Openness Openness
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
