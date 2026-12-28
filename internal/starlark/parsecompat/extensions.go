package parsecompat

import (
	cstparser "github.com/albertocavalcante/starlark-cst-go/parser"
	cstsyntax "github.com/albertocavalcante/starlark-cst-go/syntax"
)

// SemanticExtension describes a static-semantics or runtime Starlark extension
// that is not in the official Starlark specification
// (https://github.com/bazelbuild/starlark/blob/master/spec.md) and is enforced
// outside the grammar (for example by resolvers, checkers, or hosts).
type SemanticExtension struct {
	Name            string
	Status          cstsyntax.ExtensionStatus
	Implementations string
	Link            string
}

var semanticExtensions = []SemanticExtension{
	{
		Name:            "top-level-control",
		Status:          cstsyntax.ExtensionForbidden,
		Implementations: "starlark-go (by option), starlark-rust (by option)",
		Link:            "https://github.com/bazelbuild/starlark/blob/c0af0ea0/spec.md#statements",
	},
	{
		Name:            "rebind-global",
		Status:          cstsyntax.ExtensionForbidden,
		Implementations: "starlark-rust, starlark-go (by option), Bazel Java (by option)",
		Link:            "https://github.com/bazelbuild/starlark/blob/c0af0ea0/spec.md#name-binding",
	},
	{
		Name:            "recursion",
		Status:          cstsyntax.ExtensionImplementationOnly,
		Implementations: "starlark-rust, starlark-go (by option)",
		Link:            "https://github.com/bazelbuild/starlark/blob/c0af0ea0/spec.md#function-calls",
	},
	{
		Name:            "host-builtins",
		Status:          cstsyntax.ExtensionImplementationOnly,
		Implementations: "host-specific (struct, chr, ord)",
		Link:            "https://github.com/bazelbuild/starlark/blob/c0af0ea0/spec.md#built-in-constants-and-functions",
	},
}

// SyntaxExtensions returns the canonical list of Starlark syntax extensions
// recognized by Sky's CST parser, with status, implementations, and source links.
// The single source of truth lives in starlark-cst-go/syntax.Extensions.
func SyntaxExtensions() []cstsyntax.ExtensionInfo {
	return cstsyntax.Extensions()
}

// SemanticExtensions returns the list of non-grammar Starlark extensions
// (static/runtime semantics beyond the Starlark spec).
func SemanticExtensions() []SemanticExtension {
	out := make([]SemanticExtension, len(semanticExtensions))
	copy(out, semanticExtensions)
	return out
}

// FindSyntaxExtensions parses src with the CST parser and returns every use of
// a syntax extension listed in SyntaxExtensions.
func FindSyntaxExtensions(src []byte) []cstsyntax.ExtensionUse {
	parsed := cstparser.ParseFile(src)
	return cstsyntax.FindExtensions(parsed.Root())
}

// SupplementalSyntaxExtension describes syntax not yet recognized by the CST detector.
type SupplementalSyntaxExtension struct {
	Name            string
	Status          cstsyntax.ExtensionStatus
	Implementations string
	Link            string
}

// SupplementalSyntaxExtensions lists known non-spec syntax accepted by Sky
// that the CST extension detector does not yet identify.
func SupplementalSyntaxExtensions() []SupplementalSyntaxExtension {
	return []SupplementalSyntaxExtension{{
		Name:            "line-joining",
		Status:          cstsyntax.ExtensionImplementationOnly,
		Implementations: "buildtools, starlark-cst-go",
		Link:            "https://github.com/bazelbuild/starlark/blob/c0af0ea0/spec.md#lexical-elements",
	}}
}
