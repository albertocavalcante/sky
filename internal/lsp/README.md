# Choosing a Starlark server

Use `lsp.NewServer(onExit)` for standard Starlark builtin lookup. A file named
`BUILD` gets the same core documentation as a file named `example.star`.
Use `lsp.NewServerWithProvider(onExit, provider)` to supply other metadata
while keeping that same plain classification.

## Migrating a filename-aware caller

Previously both constructors selected a host from the filename. Callers that
rely on this behavior must now supply a classifier. The bundled `skyls` CLI
does this at startup, so editor configurations stay the same.

```go
server := lsp.NewServerWithDialect(onExit, classifier.NewDefaultClassifier(), dialects.NewProvider())
```

If you already provide custom builtins, replace `dialects.NewProvider()` in
that call with your provider. Use a custom `classifier.Classifier` to select
other dialects. It receives a decoded path and returns the dialect and file
kind. A nil classifier or a classification error selects standard Starlark.
A nil provider keeps the existing hardcoded completion fallback.

The classifier and provider are shared across requests. Use concurrency-safe
implementations and keep classification fast and deterministic. Workspace
indexing uses the same classifier for files it already discovers. Classifying
a new extension does not add that extension to workspace discovery.

## Semantic highlighting

The plain server treats label-shaped strings as strings and gives no special
meaning to `native`. An optional `builtins.SemanticProvider` can supply label
prefixes and namespace names for each document. Lexical bindings take
precedence over namespace names. Full and range requests use the same rules.

The bundled provider recognizes strings starting with `//`, `:` or `@` in
Bazel and Buck2 files. This is a highlighting heuristic. It does not validate
or resolve labels. Only Bazel extension files get the `native` namespace.
The default classifier currently treats all `.bzl` files as Bazel.

Module suggestions, load paths and lint rules still have their own host
assumptions.
