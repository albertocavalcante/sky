# skyls LSP Server - Handoff Document

> **Status: Historical draft.** This document records proposals or a past handoff; individual items may have changed or shipped. Verify current behavior in the [Sky documentation](https://albertocavalcante.github.io/sky/) and source before relying on it.

**Date:** 2026-02-04
**Status:** Core Features Complete, Integrated into sky CLI

## Overview

`skyls` is the Language Server Protocol (LSP) implementation for the Sky Starlark toolchain. It provides IDE integration by exposing existing Sky tools via the LSP protocol.

## Architecture

```
cmd/skyls/main.go                 # Standalone entry point
cmd/sky/main.go                   # Fat binary (sky ls -> skyls)
cmd/sky/embedded_full.go          # Embedded tools including skyls
internal/cmd/skyls/run.go         # CLI handling, stdio server setup
internal/lsp/
  ├── jsonrpc.go                  # Custom JSON-RPC 2.0 implementation (~200 lines)
  ├── jsonrpc_test.go             # JSON-RPC tests
  ├── server.go                   # LSP method routing & handlers
  └── server_test.go              # Server tests (lifecycle, sync, formatting)
```

## Design Decisions

1. **Custom JSON-RPC instead of go.lsp.dev/jsonrpc2**
   - Keeps dependencies minimal
   - ~200 lines, handles stdio framing (Content-Length)
   - Simple method routing via switch statement (no FallbackServer boilerplate)

2. **Protocol types from go.lsp.dev/protocol**
   - 100+ LSP types - not practical to write by hand
   - Well-maintained, generated from official LSP spec

3. **Reference implementation studied:** [tilt-dev/starlark-lsp](https://github.com/tilt-dev/starlark-lsp)

## Current State

### Completed ✅

| Feature                                | Handler                | Integration                            |
| -------------------------------------- | ---------------------- | -------------------------------------- |
| Initialize/Shutdown/Exit               | ✅                     | -                                      |
| Document sync (open/change/close/save) | ✅                     | -                                      |
| **Formatting**                         | ✅                     | `internal/starlark/formatter`          |
| **Diagnostics**                        | `publishDiagnostics`   | `internal/starlark/linter` + `checker` |
| **Hover**                              | `handleHover`          | `internal/starlark/docgen`             |
| **Go to Definition**                   | `handleDefinition`     | Lexical bindings and workspace index  |
| **Document Symbols**                   | `handleDocumentSymbol` | `internal/starlark/query/index`        |

### Stubbed (TODO) 🚧

| Feature    | Handler            | Integration Needed        |
| ---------- | ------------------ | ------------------------- |
| Completion | `handleCompletion` | builtins + loaded symbols |

### Not Started ❌

- Code Actions (skylint --fix)
- Find References
- Rename
- Signature Help

## Key Files to Understand

1. **internal/lsp/server.go:Handle()** - Main request router (line ~49)
2. **internal/lsp/server.go:handleFormatting()** - Example of tool integration (line ~310)
3. **internal/starlark/formatter/formatter.go:Format()** - Formatter API
4. **internal/starlark/query/** - Query API for definition/symbols
5. **internal/starlark/docgen/** - Documentation API for hover

## Next Steps (Priority Order)

1. **Completion** - Add code completion for:
   - Starlark builtins (len, str, dict, etc.)
   - Loaded symbols from load statements
   - Local definitions and assignments

2. **Code Actions** - Integrate skylint --fix
   - Return `CodeAction` with `WorkspaceEdit` for auto-fixes

### Go to Definition

Same-file navigation selects the binding's identifier in UTF-16 coordinates.
Defaults and the first iterable in a comprehension use the enclosing scope.
The cursor may sit immediately after an identifier. Keyword labels, attributes,
strings and comments do not resolve to unrelated same-named variables.

Loaded names use the workspace index when available and fall back to the local
load binding. Cross-file destinations select the exported name in the indexed
source, including individual targets in unpacking assignments. The index
represents the last workspace scan and can lag unsaved edits in the target file.

## Testing

```bash
# Run all LSP tests
go test ./internal/lsp/... -v

# Run CLI integration tests (txtar-based)
go test ./internal/cmdtest/... -v

# Build standalone server
go build ./cmd/skyls

# Build fat binary with LSP
go build -tags=sky_full ./cmd/sky

# Test manually (will wait for JSON-RPC input on stdin)
./skyls -v
# Or via fat binary:
./sky ls -v
```

## Editor Testing

To test with an editor:

1. Build: `go build -o skyls ./cmd/skyls`
2. Configure editor to use `./skyls` as LSP server for `.star`, `.bzl` files
3. Open a Starlark file and try formatting (should work)

### VS Code

```json
// settings.json
{
  "starlark.lsp.path": "/path/to/skyls"
}
```

### Neovim (nvim-lspconfig)

```lua
require('lspconfig').starlark_rust.setup{
  cmd = { '/path/to/skyls' },
  filetypes = { 'star', 'bzl', 'bazel' },
}
```

## Code Quality Notes

- Uses `strings.CutPrefix` (Go 1.20+)
- Uses `errors.As` for error type checking
- Proper mutex usage for document map
- Graceful error handling (returns empty results instead of errors to editor)

## Dependencies Added

```
go.lsp.dev/protocol v0.12.0  # LSP types
go.lsp.dev/uri v0.3.0        # URI handling (transitive)
```

## Git Log (Recent)

```
eca8b33 feat(skyls): integrate skyfmt for document formatting
a59f342 refactor(skyls): improve code quality and add server tests
f4ca546 feat(skyls): scaffold LSP server with custom JSON-RPC
8cb6abe refactor(skycov): use html/template for HTML reporter
6a0e1c6 feat(skycov): add HTML coverage reporter
d88ac34 fix: update golangci-lint config for v2 schema
```
