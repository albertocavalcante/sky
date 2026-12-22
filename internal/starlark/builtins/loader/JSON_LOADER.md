# JSON Builtins Loader

The JSON loader provides a simple, human-readable format for defining Starlark builtins. It complements the proto loader by offering a text format that is easier to edit.

## Overview

The JSON loader (`JSONProvider`) is part of the dual-format builtins loading system:

- **Proto Loader**: binary format, serves the Bazel builtins
- **JSON Loader**: text format, serves the core Starlark and `.skyi` builtins

Both loaders implement the same `Provider` interface and can be chained together using `ChainProvider`.

## JSON Schema

The JSON schema maps directly to the `builtins.Builtins` Go struct, so the loader unmarshals it directly.

### Top-Level Structure

```json
{
  "functions": [...],
  "types": [...],
  "globals": [...]
}
```

### Functions

Functions are callables available in the global scope:

```json
{
  "functions": [
    {
      "name": "function_name",
      "doc": "Function documentation",
      "params": [
        {
          "name": "param_name",
          "type": "param_type",
          "default": "default_value",
          "required": true,
          "variadic": false,
          "kwargs": false
        }
      ],
      "return_type": "return_type"
    }
  ]
}
```

**Fields:**

- `name` (string, required): Function name
- `doc` (string, optional): Documentation string
- `params` (array, optional): List of parameters
- `return_type` (string, optional): Return type

**Parameter Fields:**

- `name` (string, required): Parameter name
- `type` (string, optional): Type annotation
- `default` (string, optional): Default value as string
- `required` (boolean, optional): Whether parameter is mandatory
- `variadic` (boolean, optional): Whether this is `*args`
- `kwargs` (boolean, optional): Whether this is `**kwargs`

### Types

Type definitions (classes, structs, providers):

```json
{
  "types": [
    {
      "name": "TypeName",
      "doc": "Type documentation",
      "fields": [
        {
          "name": "field_name",
          "type": "field_type",
          "doc": "Field documentation"
        }
      ],
      "methods": [
        {
          "name": "method_name",
          "doc": "Method documentation",
          "params": [...],
          "return_type": "return_type"
        }
      ]
    }
  ]
}
```

**Fields:**

- `name` (string, required): Type name
- `doc` (string, optional): Documentation string
- `fields` (array, optional): List of fields
- `methods` (array, optional): List of methods (same format as functions)

**Field Fields:**

- `name` (string, required): Field name
- `type` (string, optional): Type annotation
- `doc` (string, optional): Documentation string

### Globals

Global variables and constants:

```json
{
  "globals": [
    {
      "name": "GLOBAL_NAME",
      "type": "global_type",
      "doc": "Global documentation"
    }
  ]
}
```

**Fields:**

- `name` (string, required): Global name
- `type` (string, optional): Type annotation
- `doc` (string, optional): Documentation string

## Complete Example

```json
{
  "functions": [
    {
      "name": "cc_library",
      "doc": "Creates a C++ library target",
      "params": [
        {
          "name": "name",
          "type": "string",
          "required": true
        },
        {
          "name": "srcs",
          "type": "list[str]",
          "default": "[]",
          "required": false
        },
        {
          "name": "deps",
          "type": "list[Label]",
          "default": "[]",
          "required": false
        },
        {
          "name": "kwargs",
          "type": "any",
          "kwargs": true
        }
      ],
      "return_type": "None"
    },
    {
      "name": "glob",
      "doc": "Returns files matching patterns",
      "params": [
        {
          "name": "include",
          "type": "list[str]",
          "required": true
        },
        {
          "name": "exclude",
          "type": "list[str]",
          "default": "[]",
          "required": false
        }
      ],
      "return_type": "list[str]"
    }
  ],
  "types": [
    {
      "name": "Label",
      "doc": "Represents a build target",
      "fields": [
        {
          "name": "name",
          "type": "string",
          "doc": "Target name"
        },
        {
          "name": "package",
          "type": "string",
          "doc": "Package path"
        }
      ],
      "methods": [
        {
          "name": "relative",
          "doc": "Returns a label relative to this label",
          "params": [
            {
              "name": "target",
              "type": "string",
              "required": true
            }
          ],
          "return_type": "Label"
        }
      ]
    }
  ],
  "globals": [
    {
      "name": "PACKAGE_NAME",
      "type": "string",
      "doc": "The name of the current package"
    },
    {
      "name": "True",
      "type": "bool",
      "doc": "Boolean true constant"
    }
  ]
}
```

## Usage

### Basic Usage

```go
import (
    "github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
    "github.com/albertocavalcante/sky/internal/starlark/filekind"
)

// Create JSON provider
provider := loader.NewJSONProvider()

// Load builtins for a dialect and file kind
builtins, err := provider.Builtins("starlark", filekind.KindStarlark)
if err != nil {
    // Handle error
}

// Use builtins...
for _, fn := range builtins.Functions {
    fmt.Printf("Function: %s\n", fn.Name)
}
```

### Chaining with Proto Provider

```go
import (
    "github.com/albertocavalcante/sky/internal/starlark/builtins"
    "github.com/albertocavalcante/sky/internal/starlark/builtins/loader"
)

// Create both providers
protoProvider := loader.NewProtoProvider()
jsonProvider := loader.NewJSONProvider()

// Chain them: proto first (standard), JSON second (custom)
chain := builtins.NewChainProvider(protoProvider, jsonProvider)

// Load builtins - merges results from both
builtins, err := chain.Builtins("bazel", filekind.KindBUILD)
```

## File Organization

JSON files are organized by dialect and file kind:

```
internal/starlark/builtins/loader/data/json/
├── starlark-core.json    # Core Starlark builtins
├── starlark-skyi.json    # Sky interface files
└── example-schema.json   # Schema example, not loaded
```

The loader embeds only the files listed in `json_loader.go`. To add one, add an
`//go:embed` variable and a case in `ReadFile`.

## Conversion from starpls

Use the `convert-starpls-json` tool to convert starpls JSON format to our format:

```bash
# Build the tool
cd tools/convert-starpls-json
go build

# Run conversion
./convert-starpls-json \
  -input=/path/to/starpls/data \
  -output=../../internal/starlark/builtins/loader/data/json
```

The loader does not embed or serve these `bazel-*.json` files; Bazel builtins
come from the proto loader.

The tool converts:

- `build.builtins.json` → `bazel-build.json`
- `bzl.builtins.json` → `bazel-bzl.json`
- `workspace.builtins.json` → `bazel-workspace.json`
- `module-bazel.builtins.json` → `bazel-module.json`

## Implementation Details

### Caching

The JSON provider includes built-in caching:

1. First load: Reads file, parses JSON, caches result
2. Subsequent loads: Returns cached result (no I/O or parsing)
3. Thread-safe: Uses `sync.RWMutex` for concurrent access

### Error Handling

The loader handles errors gracefully:

- Missing file: Returns error with clear message
- Malformed JSON: Returns JSON parse error
- Unsupported dialect/kind: Returns error indicating unsupported combination

## Supported Dialects and File Kinds

`JSONProvider` supports the `starlark` dialect:

- `KindStarlark`: generic Starlark files (`.star`, `.sky`)
- `KindSkyI`: Sky interface files (`.skyi`)

`ProtoProvider` supports the `bazel` dialect, with data for:

- `KindBUILD`: BUILD files (`BUILD`, `BUILD.bazel`)
- `KindWORKSPACE`: WORKSPACE files

The data files for `.bzl` and `MODULE.bazel` are empty placeholders, so
`ProtoProvider` returns `ErrEmptyData` for `KindBzl` and `KindMODULE`.

Neither loader has Buck2 data. `internal/starlark/dialects` composes the
builtins for Buck2 and other dialects.

## Comparison with Proto Loader

| Feature           | JSON Loader            | Proto Loader             |
| ----------------- | ---------------------- | ------------------------ |
| Format            | Text (JSON)            | Binary (protobuf)        |
| Human-readable    | Yes                    | No (binary), Yes (pbtxt) |
| Easy to edit      | Yes                    | Requires proto tools     |
| Size on disk      | Larger                 | Smaller (binary)         |
| Conversion needed | No                     | Yes (from proto schema)  |
| Best for          | Core Starlark, `.skyi` | Bazel                    |

## Testing

The JSON loader has these tests:

- **Unit tests**: `json_loader_test.go`
  - Filename mapping
  - JSON parsing
  - Caching behavior
  - Concurrent access
  - Schema mapping

- **Integration tests**: `chain_integration_test.go`
  - ChainProvider with proto + JSON
  - Fallback behavior
  - Real-world scenarios

- **Benchmarks**:
  - First load performance
  - Cached load performance
  - JSON unmarshal performance

Run tests:

```bash
cd internal/starlark/builtins/loader
go test -v
go test -bench=.
```

## Future Enhancements

Potential improvements:

1. **Schema validation**: JSON schema for validation
2. **Compression**: Gzip compression for embedded JSON
3. **Lazy loading**: Load only requested sections
4. **Hot reload**: Watch for file changes and reload
5. **Remote loading**: Load from URLs or registries

## Contributing

When adding new JSON builtin files:

1. Follow the schema exactly (validates via tests)
2. Include comprehensive documentation strings
3. Use consistent type annotations
4. Add tests for new dialects/file kinds
5. Update this documentation

## References

- [builtins.Builtins struct](../provider.go) - Go struct definition
- [Proto loader](./proto_loader.go) - Alternative loader
- [ChainProvider](../provider.go) - Provider chaining
- [starpls](https://github.com/withered-magic/starpls) - Original data source
