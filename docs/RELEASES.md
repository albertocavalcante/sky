# Releases and Snapshots

Sky has published two pre-releases, `v0.1.0-rc.0` and `v0.1.0-rc.1`,
with binaries and a `checksums.txt` file on their
[GitHub Releases](https://github.com/albertocavalcante/sky/releases) pages. See
the [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/)
for how to use them. The automated Snapshot workflow is separate: every other
build is untagged and is identified by commit metadata:

```text
v0.0.0-YYYYMMDDHHMMSS-<commit12>
```

- `YYYYMMDDHHMMSS` is the UTC commit timestamp.
- `<commit12>` is the first 12 characters of the commit hash.
- The full commit hash and commit timestamp are embedded in binaries.

For snapshots this keeps distribution simple: no mutable labels and no release
promotion state.

## Building Locally

```bash
version="$(go run ./tools/release)"
ldflags="$(go run ./tools/release ldflags)"
go build -trimpath -ldflags="-s -w ${ldflags}" -o dist/sky ./cmd/sky
./dist/sky version
```

## GitHub Artifacts

The Snapshot workflow builds binaries for Linux, macOS, and Windows. It attaches
artifacts to the workflow run. The Snapshot workflow does not create tags or GitHub Releases; the release
candidates above were published outside it.
