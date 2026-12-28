# Sky - Starlark

Starlark language support with formatting, linting, and analysis

> **This extension is a preview and not stable yet.** Like the rest of Sky, it is
> pre-release software. Expect breaking changes to its settings and commands, and
> to the `skyls` language server, without a deprecation period.

## Features

- Syntax highlighting for Starlark files
- Language server integration via `skyls`
- Completion, diagnostics, hover, go to definition and formatting through `skyls`
- Starlark debugging via `skydap` (line, conditional, hit-count, logpoint, function, and test assertion exception breakpoints; stepping across `load()`; watch/hover/REPL evaluation)
- Inline **Run Test** (`skytest`) and **Debug Test** (`skydap`) CodeLens actions for zero-argument `test_*` functions
- Buck2 Starlark attach debugging via `skydap --attach-buck2`

## Installation

### Build and install a VSIX

From a clone of this repository, use Node.js 22.18 or later and pnpm to build the extension:

```bash
cd editors/code
pnpm install --frozen-lockfile
pnpm run package
code --install-extension sky-starlark-*.vsix
```

The last command requires the VS Code `code` command on your PATH. You can also
run **Extensions: Install from VSIX...** from the Command Palette and select
the generated file.

## Configuration

| Setting                      | Description                                                                   | Default          |
| ---------------------------- | ----------------------------------------------------------------------------- | ---------------- |
| `sky-starlark.server.path`   | Absolute path to the `skyls` binary. User or remote settings only             | `""` (uses PATH) |
| `sky-starlark.debugger.path` | Absolute path to the `skydap` binary. User or remote settings only            | `""` (uses PATH) |
| `sky-starlark.test.path`     | Absolute path to the `skytest` binary for Run Test CodeLens. User/remote only | `""` (uses PATH) |
| `sky-starlark.buck2.path`    | Absolute path to the `buck2` binary for Buck2 attach. User/remote only        | `""` (uses PATH) |
| `sky-starlark.trace.server`  | Trace LSP communication                                                       | `"off"`          |

To trace, also set the log level of the **Sky - Starlark** output to **Trace**, with
**Developer: Set Log Level...**. At any other level nothing is traced, and at that
level `off` counts as `messages`.

VS Code ignores `sky-starlark.server.path`, `sky-starlark.debugger.path`,
`sky-starlark.test.path`, and `sky-starlark.buck2.path` in workspace settings,
so a repository cannot choose which program the extension runs. If you set any
of them in `.vscode/settings.json`, move them to your user settings.

If `skyls` does not answer within 30 seconds of starting, the extension stops it
and shows an error. Use **Sky - Starlark: Restart Language Server** to try again.

## Requirements

- VS Code 1.107.0 or later, or an editor based on it
- `skyls` language server in PATH (or configure `sky-starlark.server.path`)
- `skydap` debugger in PATH for debugging (or configure `sky-starlark.debugger.path`)
- `skytest` in PATH for **Run Test** CodeLens (or configure `sky-starlark.test.path`)

## Commands

| Command                                   | Description                                         |
| ----------------------------------------- | --------------------------------------------------- |
| `Sky - Starlark: Restart Language Server` | Restart the language server                         |
| `Sky - Starlark: Debug Current File`      | Launch `skydap` on the active Starlark editor       |
| `Sky - Starlark: Run Test`                | Run a `test_*` function with `skytest`              |
| `Sky - Starlark: Debug Test`              | Debug a `test_*` function with `skydap` `mode:test` |

## Development

```bash
# Install dependencies
pnpm install --frozen-lockfile

# Build
pnpm run build

# Watch mode
pnpm run watch

# Checks to run before a pull request
pnpm run typecheck && pnpm run lint && pnpm run format:check

# Launch Extension Development Host
# Press F5 in VS Code
```

List files copied from other projects in `scripts/notices.mts`, so that the package keeps their
licence texts.

## License

Apache-2.0. The packaged extension includes other people's software; `ThirdPartyNotices.txt` in
it lists that software with its licences.
