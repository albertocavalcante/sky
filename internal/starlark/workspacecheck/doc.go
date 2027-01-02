// Package workspacecheck performs cross-file and Bzlmod graph static analysis
// for Bazel Starlark files, and checks loads between Buck2 files.
//
// It is designed to be shared by both the skycheck CLI and the skyls language
// server without duplicating repository discovery, MODULE.bazel parsing, or
// load-graph analysis.
package workspacecheck

// Diagnostic codes emitted by workspacecheck.
const (
	// CodeLoadPrivateSymbol reports loading a private symbol (starting with "_").
	CodeLoadPrivateSymbol = "load-private-symbol"

	// CodeLoadUnresolvedTarget reports an intra-repo load whose target file does
	// not exist, whose target package lacks a BUILD or BUILD.bazel file, or that
	// crosses a nested subpackage boundary.
	CodeLoadUnresolvedTarget = "load-unresolved-target"

	// CodeLoadMissingSymbol reports loading a symbol not exported by an existing,
	// syntactically valid intra-repo .bzl or .scl file.
	CodeLoadMissingSymbol = "load-missing-symbol"

	// CodeBzlLoadVisibilityViolation reports an intra-repo load that violates a
	// target .bzl/.scl file's static visibility() declaration.
	CodeBzlLoadVisibilityViolation = "bzl-load-visibility-violation"

	// CodeLoadCycle reports a directed cycle in the intra-repo load() graph.
	CodeLoadCycle = "load-cycle"

	// CodeBzlmodRepoNameMismatch reports loading via a Bzlmod module's original
	// name when MODULE.bazel aliases it via repo_name and provides no other
	// apparent binding for the original name.
	CodeBzlmodRepoNameMismatch = "bzlmod-reponame-mismatch"

	// CodeBzlmodDevDepLeak reports loading from a repository declared only with
	// dev_dependency = True in MODULE.bazel from a non-dev file.
	CodeBzlmodDevDepLeak = "bzlmod-dev-dep-leak"
)
