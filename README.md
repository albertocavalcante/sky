# sky

[![CI](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml/badge.svg)](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/albertocavalcante/sky)](https://goreportcard.com/report/github.com/albertocavalcante/sky)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/albertocavalcante/sky)](go.mod)

A Go toolchain for Starlark, the configuration language used by Bazel, Buck,
and other build systems.

> [!WARNING]
> **Sky is pre-release software and not stable yet.** Expect breaking changes to
> its commands, flags, output, settings, configuration files and Go packages,
> without a deprecation period.

## Tools

The status compares the tools with each other. None of them is stable, including
those marked Beta.

| Tool       | Description                            | Status       |
| ---------- | -------------------------------------- | ------------ |
| `sky`      | Plugin-first CLI and unified interface | Beta         |
| `skyfmt`   | Code formatter (buildifier-based)      | Beta         |
| `skylint`  | Linter with configurable rules         | Beta         |
| `skytest`  | Test runner for Starlark tests         | Beta         |
| `skydoc`   | Documentation generator                | Alpha        |
| `skyquery` | Query tool for Starlark sources        | Alpha        |
| `skycheck` | Static analyzer for semantic checks    | Experimental |
| `skyrepl`  | Interactive REPL                       | Experimental |
| `skycov`   | Code coverage reporter                 | Experimental |
| `sky-ci`   | CI test result reporter                | Experimental |
| `skyls`    | Language Server Protocol (LSP)         | Experimental |

Documentation is available on the [Sky site](https://albertocavalcante.github.io/sky/).
See also the [GitHub Action](sky-action/README.md), [VS Code extension](editors/code/README.md),
and [plugin examples](examples/plugins/).
For common setup and runtime problems, see [troubleshooting](https://albertocavalcante.github.io/sky/getting-started/troubleshooting/).

## Installation

See the [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/)
for the full instructions. In short:

### Release binaries

The latest release is
[`v0.1.0-rc.1`](https://github.com/albertocavalcante/sky/releases/tag/v0.1.0-rc.1)
(2026-02-06). It predates the current `main` branch. Every plain binary in the
release is listed in `checksums.txt`; the installation guide shows how to verify
it.

`go install` by module path with a version suffix (`@latest`, `@main`) does
not work, because `go.mod` has a `replace` directive.

### From source

Building from a clone is meant for contributors. It needs Go 1.27 or later
(`go.mod` also sets `toolchain go1.27.5`) and read access to the private CST
modules listed in `go.mod`.

```bash
git clone https://github.com/albertocavalcante/sky.git
cd sky
go build -o bin/ ./cmd/...
```

Add `-tags=sky_full` to build the fat `sky` binary with all tools embedded.

### Tags

Two release candidates are tagged: `v0.1.0-rc.0` and `v0.1.0-rc.1`. Builds that
are not tagged use the version scheme in [docs/RELEASES.md](docs/RELEASES.md).
See [GitHub releases](https://github.com/albertocavalcante/sky/releases) for published release notes and assets.

## Usage

### Unified CLI (`sky`)

```bash
# Format files
sky fmt file.star

# Lint files
sky lint file.star

# Run static analysis
sky check file.star

# Generate documentation
sky doc file.star

# Summarize test results
sky test -json tests/ | sky ci

# Start LSP server (for editor integration)
sky ls
```

### Standalone tools

Each tool can also be used directly:

```bash
skyfmt -w file.star      # Format in place
skylint file.star        # Lint
skycheck file.star       # Static analysis
skydoc -format json file.star  # Generate JSON docs
```

### Editor Integration (LSP)

`skyls` provides Language Server Protocol support for editors:

**Features:**

- Diagnostics (errors/warnings from skylint + skycheck)
- Hover documentation
- Go to definition
- Completion and signature help
- Semantic highlighting
- Document and workspace symbols
- Folding ranges, document links and inlay hints
- Code formatting

Rename, references, and code actions are experimental.

**VS Code** (user settings; ignored in workspace settings):

```json
{
  "sky-starlark.server.path": "/path/to/skyls"
}
```

**Neovim (0.11 or later):**

```lua
-- nvim-lspconfig has no entry for skyls (checked 2026-12-22)
vim.lsp.config('skyls', {
  cmd = { 'skyls' },
  filetypes = { 'bzl', 'starlark', 'tiltfile' },
  root_markers = { 'WORKSPACE', 'WORKSPACE.bazel', 'MODULE.bazel', '.buckconfig', 'Tiltfile', '.git' },
})
vim.lsp.enable('skyls')
```

## Plugin System

`sky` supports a plugin-first architecture. Unknown commands are resolved to
installed plugins, so you can add commands without changing Sky.

```bash
# Install a plugin
sky plugin install my-plugin

# List installed plugins
sky plugin list

# Search marketplaces
sky plugin search formatter
```

See the [plugin guide](https://albertocavalcante.github.io/sky/plugins/) for plugin development details.

## Project Layout

```
cmd/           CLI entrypoints
internal/      Tool implementations, LSP, analysis, configuration and plugins
pkg/           Public plugin SDK
dialects/      Dialect files (builtins declarations)
editors/       Editor integrations
sky-action/    GitHub Action
docs/          Website, design notes and contributor guides
examples/      Example plugins
tools/         Build and development tools
```

## Development

### Prerequisites

- Go 1.27 or later (see `go.mod`)
- Bazel 9.0.0 (see `.bazelversion`; needed for the Bazel-backed `just build`, `just test` and `just lint` recipes and `bazel` commands, not plain `go build` or `go test`)
- [just](https://github.com/casey/just) (optional, for task runner)
- [lefthook](https://github.com/evilmartians/lefthook) (optional, for git hooks)

### Quick Start

```bash
# Using just (build, test and lint run Bazel; format does not)
just build      # Build all targets (Bazel)
just test       # Run all tests (Bazel)
just lint       # Run linter (Bazel nogo)
just format     # Format code

# Using Go directly (no Bazel needed)
go build ./...
go test ./...

# Using Bazel
bazel build //...
bazel test //...
```

### Build Variants

```bash
# Minimal sky binary (dispatches to external tools)
go build ./cmd/sky

# Fat binary with all tools embedded
go build -tags=sky_full ./cmd/sky

# Cross-compile for Linux (amd64, arm64), macOS (arm64) and Windows (amd64)
just dist-all
```

### Git Hooks

Pre-commit hooks ensure code quality before commits:

```bash
# Install git hooks (one-time setup)
just hooks
# or: lefthook install

# Run pre-commit checks manually
just pre-commit
```

Hooks check: formatting, go.mod tidy, build, and tests.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

Apache 2.0 - See [LICENSE](LICENSE) for details.
