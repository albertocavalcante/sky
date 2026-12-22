# Choosing a Starlark server

Use `lsp.NewServer(onExit)` for standard Starlark builtin lookup. A file named
`BUILD` gets the same core documentation as a file named `example.star`.
Use `lsp.NewServerWithProvider(onExit, provider)` to supply other metadata
while keeping that same plain classification.

## Migrating a filename-aware caller

Previously both constructors selected a host from the filename. Callers that
rely on this behavior must now supply a classifier:

```go
server := lsp.NewServerWithDialect(onExit, classifier.NewDefaultClassifier(), dialects.NewProvider())
```

If you already provide custom builtins, replace `dialects.NewProvider()` in
that call with your provider. Use a custom `classifier.Classifier` to select
other dialects. It receives a decoded path and returns the dialect and file
kind. A nil classifier or a classification error selects standard Starlark.
A nil provider keeps the existing hardcoded keyword and builtin function
completions.

The classifier and provider are shared across requests. Use concurrency-safe
implementations and keep classification fast and deterministic. Workspace
indexing uses the same classifier for files it already discovers. Classifying
a new extension does not add that extension to workspace discovery.

`lsp.NewProjectServer(onExit, provider, logger)` is what `skyls` runs. It classifies
by the `[dialect]` table of each project's `sky.toml`, and by marker files such as
`.buckconfig`. See `dialect_config.go`.

## Lint configuration

Lint findings and quick fixes use the configuration that `skylint` finds for the
directory of the document, whichever constructor you use. See `lint_config.go`.
The server never runs a Starlark configuration (`config.sky`, `sky.star`): it
uses the default rules and says so. Do not import `internal/skyconfig/loader`
here, because that links the interpreter. A configuration that cannot be used is
reported with `window/showMessage`.

## Semantic highlighting

The plain server treats label-shaped strings as strings and gives no special
meaning to `native`. An optional `builtins.SemanticProvider` can supply label
prefixes and namespace names for each document. Lexical bindings take
precedence over namespace names. Full and range requests use the same rules.

The bundled provider recognizes strings starting with `//`, `:` or `@` in
Bazel and Buck2 files. This is a highlighting heuristic. It does not validate
or resolve labels. Only Bazel extension files get the `native` namespace.
The default classifier treats all `.bzl` files as Bazel. The classifier of
`NewProjectServer` does so unless the project chooses another dialect.

## Module suggestions

The plain server suggests no predeclared modules such as `json`, `math` or
`time`. An optional `builtins.ModuleProvider` can supply modules for each
document as `builtins.TypeDef` values. Completion offers each module name and,
after a dot, its methods as functions and its fields as constants. Providers
without this capability, and a nil provider, offer no modules.

A binding of the same name in the document hides the module, including
parameters, local and loaded names. While the user is typing, the server
replaces the dotted prefix with a placeholder name before parsing. When the rest
of the buffer still does not parse, it parses only the text before the cursor
and then closes one open call. If that also fails, the module is suggested.
Other unclosed brackets and unfinished blocks are not repaired yet.
Tab-indented buffers parse like space-indented ones (see `tabindent.go`), so
shadowing works for them too.

The bundled provider keeps suggesting `json`, `math` and `time` in every file,
as before. Which hosts predeclare which of these modules is not yet modeled.

## Repository roots

A label such as `//pkg:defs.bzl` is relative to a repository root. An optional
`builtins.RepositoryProvider` names the files that mark one. Document links and
go to definition use the nearest marked directory at or above the importing
file, even when the client opened a subdirectory of the repository. Targets
outside the opened folder are not linked. Without a marker or this capability,
the root is the opened folder. It is also tried when the marked directory is
above it and does not contain the file, so a stray marker in a parent directory
does not hide links. Markers are read from disk, so an unsaved one has no effect.

The bundled provider uses `MODULE.bazel`, `REPO.bazel`, `WORKSPACE.bazel` and
`WORKSPACE` for Bazel files. It has no markers for Buck2 cells, so links in a
nested cell still use the opened folder.

With several workspace folders, the opened folder is the one that holds the
importing file. For nested folders the nearest is tried first, then the outer
ones for a file that the nearest does not have.

Rename of a public macro parameter does not trust a single root, because the
root can depend on where the build runs. It is refused when a file loads a macro
of that name and:

- the label starts with `//`, `@//` or `@@//`, and the path of the renamed file
  ends in the label's path, ignoring case; or
- the label starts with `:`, and it names the renamed file from any directory at
  or above the importer.

It is also refused when a load anywhere in the opened folders does not resolve
to an existing file, which includes every load from an external repository, or
when an opened folder is not on disk.

This refuses some safe renames, even in a single module. For example, when
`a/defs.bzl` and `a/b/defs.bzl` define the same macro and a file in `a/b` loads
`:defs.bzl`, the parameter in `a/defs.bzl` cannot be renamed.

Rename is also refused when the repository root is above the opened folders,
because callers outside them are not visible. Open the repository root
instead. A stray marker in a parent directory has the same effect: remove it, or
add a marker to the project.

A `:` label in a build file that is used for another directory, such as the
`build_file` of `new_local_repository`, is checked only against the directories
above that build file.

Load paths and lint rules still have other host assumptions.
