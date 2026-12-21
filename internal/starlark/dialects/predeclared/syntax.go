package predeclared

import (
	"github.com/albertocavalcante/sky/internal/starlark/builtins"
	"github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// bazelSyntax lists what Bazel rejects in each kind of file although
// go.starlark.net accepts it. Bazel 7.7.3, 8.9.0 and 9.3.2 agree on all of
// it. The sources, with lines of 9.3.2 unless noted:
//
//   - Top-level if and for, functions, star arguments and load: DotBazelFileSyntaxChecker.java,
//     called for BUILD (PackageFactory.java:585), WORKSPACE
//     (WorkspaceFactory.java:113 in 8.9.0), MODULE.bazel
//     (CompiledModuleFile.java:109, the one kind that allows a literal
//     **{...}), REPO.bazel (RepoFileFunction.java:157) and VENDOR.bazel
//     (VendorFileFunction.java:121).
//   - Loads first: Resolver.java:1291 and the default of FileOptions.java,
//     which applies to .bzl and .scl files. BUILD (PackageFunction.java:1356)
//     and WORKSPACE (WorkspaceFileFunction.java:167 in 8.9.0) files opt out.
//   - Bytes: Lexer.java:856 knows no string prefix but r.
var bazelSyntax = map[filekind.Kind]builtins.SyntaxRules{
	filekind.KindBUILD:     {Files: "BUILD files", NoControl: true, NoFunctions: true, NoStarArgs: true, NoBytes: true},
	filekind.KindWORKSPACE: {Files: "WORKSPACE files", NoControl: true, NoFunctions: true, NoStarArgs: true, NoBytes: true},
	filekind.KindMODULE:    {Files: "MODULE.bazel files", NoControl: true, NoFunctions: true, NoStarArgs: true, LiteralStarStarArgs: true, NoLoad: true, NoBytes: true},
	filekind.KindREPO:      {Files: "REPO.bazel files", NoControl: true, NoFunctions: true, NoStarArgs: true, NoLoad: true, NoBytes: true},
	filekind.KindVENDOR:    {Files: "VENDOR.bazel files", NoControl: true, NoFunctions: true, NoStarArgs: true, NoLoad: true, NoBytes: true},
	filekind.KindBzl:       {Files: ".bzl files", LoadsFirst: true, NoBytes: true},
	filekind.KindScl:       {Files: ".scl files", LoadsFirst: true, NoBytes: true},
}

// bazelMissingCore are the core names of go.starlark.net that Bazel's
// MethodLibrary.java does not define. set is absent from Bazel 7 only.
var bazelMissingCore = []string{"bytes", "chr", "ord"}
