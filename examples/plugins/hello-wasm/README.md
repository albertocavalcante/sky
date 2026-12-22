# hello-wasm

A minimal WASM Sky plugin example.

This plugin demonstrates how to build a plugin that runs as WebAssembly in a
sandboxed environment.

## What it Shows

- Building plugins for WASI (WebAssembly System Interface)
- Argument parsing without the `flag` package
- Working within WASM sandbox limitations

## Build

### With Go

```bash
GOOS=wasip1 GOARCH=wasm go build -o plugin.wasm
```

### With TinyGo

```bash
tinygo build -o plugin.wasm -target=wasip1 .
```

## Install

```bash
sky plugin install --path ./plugin.wasm hello-wasm
```

## Usage

```bash
# Basic usage
sky hello-wasm

# Custom greeting
sky hello-wasm -name "Sky User"

# Show version
sky hello-wasm --version

# Show all plugin environment variables
sky hello-wasm --env

# Show help
sky hello-wasm --help
```

## Output

```
Hello from WASM, World!
(Running in WASM sandbox)
```

Mount a workspace to see its path:

```bash
sky plugin run --wasi-workspace . hello-wasm
```

```
Hello from WASM, World!
Workspace: /workspace
(Running in WASM sandbox)
```

## WASI Limitations

WASM plugins run in a sandboxed environment with these restrictions:

### Filesystem Access Is Opt-In

A plugin sees no files unless you run it with `sky plugin run` and one of these
flags, which mount a directory read-only:

| Flag                   | Mounted at   |
| ---------------------- | ------------ |
| `--wasi-workspace DIR` | `/workspace` |
| `--wasi-config DIR`    | `/config`    |

Some platforms do not support these mounts, and `sky` then reports an error.
Host clocks and randomness also need a grant: `--wasi-clock` and
`--wasi-random`.

### No Network Access

WASM plugins cannot make network requests. All I/O happens through:

- stdin/stdout/stderr streams
- Environment variables

### Limited Memory

Memory is capped at 256 MiB.

### No External Processes

WASM plugins cannot spawn subprocesses. All processing must happen
within the plugin itself.

## When to Use WASM Plugins

WASM plugins are ideal for:

- Portable plugins that work across all platforms without recompilation
- Sandboxed execution (security-sensitive environments)
- Simple text transformation or analysis

For plugins that need:

- Write access to files
- Network requests
- More than 256 MiB of memory
- External process execution

Use a **native plugin** instead.

## TinyGo Compatibility

TinyGo supports only part of the Go standard library. This example parses its
arguments by hand and does not use the `flag` package.

## Environment Variables

The plugin reads these Sky environment variables:

| Variable             | Description                         |
| -------------------- | ----------------------------------- |
| `SKY_PLUGIN`         | Always "1" when running as a plugin |
| `SKY_PLUGIN_MODE`    | "exec" or "metadata"                |
| `SKY_PLUGIN_NAME`    | The registered plugin name          |
| `SKY_WORKSPACE_ROOT` | `/workspace`, if mounted            |
| `SKY_CONFIG_DIR`     | `/config`, if mounted               |
| `SKY_OUTPUT_FORMAT`  | "text" or "json"                    |
| `SKY_NO_COLOR`       | "1" if color should be disabled     |
| `SKY_VERBOSE`        | Verbosity level (0-3)               |
