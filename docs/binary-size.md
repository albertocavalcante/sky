# Binary size budget

Every CLI under `cmd/` is built on each pull request and compared with the
sizes recorded in [`.binary-size.json`](../.binary-size.json). The `Binary
Size` CI job fails when a binary grows past its budget and writes a
current-versus-budget table to the job summary.

## What is measured

- Targets: each directory under `cmd/`, plus `sky` built with `-tags sky_full`
  (reported as `sky_full`).
- Build: `linux/amd64`, `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`,
  the same flags as `release.yml` minus the version `-X` flags.
- Go version: the toolchain pinned in `go.mod`. Sizes differ across Go
  releases, so locally run with `GOTOOLCHAIN=go<version>` from `go.mod`; the
  script warns when the budget was recorded with a different version.

- Requires `jq` (preinstalled on GitHub-hosted Ubuntu runners; `brew install jq`).

## Rules

| Change | Result |
| --- | --- |
| Binary grows by more than `max(5%, 256 KiB)` over its budget | CI fails |
| Binary shrinks by more than the same threshold | CI passes with a notice to update the budget |
| New or removed binary not in the budget | CI fails until the budget is updated |

When CI fails, either shrink the binary or run `just size-update` and commit
the new `.binary-size.json` in the same PR, with the reason in the PR
description. When a binary shrinks, run `just size-update` to lock in the gain.

## Commands

```bash
just size         # print bytes per binary
just size-check   # what CI runs
just size-update  # rewrite .binary-size.json
tools/binary-size/binary-size.sh measure --json sizes.json   # machine-readable
```

## Investigating growth

Build without `-s -w` so symbols remain, then rank them:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /tmp/skylint ./cmd/skylint
go tool nm -size -sort size /tmp/skylint | head -30   # largest symbols
go version -m /tmp/skylint                            # modules linked in
go list -deps ./cmd/skylint | grep -c .               # package count
go list -f '{{.ImportPath}}: {{join .Imports " "}}' -deps ./cmd/skylint \
  | grep ' net/http\b' | cut -d: -f1                  # who imports a package
```

`go tool nm -size` lists symbol sizes; sum them per package to see which
dependencies dominate. Heavy imports such as `net/http` (with `crypto/tls`),
`google.golang.org/protobuf` and `wazero` are linked into every binary that
reaches them, even for a single call. Check with `go list -deps` whether a
dependency is reachable from a CLI before blaming code in this repository.

## Known heavy dependency chains

SARIF export (`--format=sarif`, added in #104) links this chain into `skylint`,
`skycheck` and `skyls` (through `internal/starlark/linter`):

```text
internal/sarifexport -> github.com/albertocavalcante/sarif-go
  -> github.com/owenrumney/go-sarif/v3 (pkg/report/v210/sarif)
  -> github.com/xeipuuv/gojsonschema (+ gojsonpointer, gojsonreference)
  -> net/http -> crypto/tls, crypto/x509, net/mail, mime, text/template
```

Verify with
`go list -f '{{.ImportPath}}: {{join .Imports " "}}' -deps ./cmd/skylint | grep ' net/http\b'`
(the importer is `gojsonschema`). Unstripped symbol bytes in `skylint` after
#104: `net/http` 318 KB, `crypto/*` 1.05 MB, `text/template` 129 KB,
`gojsonschema` and friends 131 KB, `go-sarif` 74 KB, `sarif-go` 20 KB.
