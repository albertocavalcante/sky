# Releases and Snapshots

Sky has published pre-releases. The binaries and a `checksums.txt` file are on
their [GitHub Releases](https://github.com/albertocavalcante/sky/releases) pages. See
the [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/)
for how to use them. Every other build is a snapshot: it is untagged and is
identified by commit metadata:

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
artifacts to the workflow run. It does not create tags or publish GitHub
Releases. It can draft a pre-release, described below.

Each artifact also has two files. Keep them with the binaries when you pass them
on:

- `LICENSE`: Sky's own licence.
- `ThirdPartyNotices.txt`: the licences of the code inside the binaries.
  `tools/notices` writes it from the modules recorded in them. The build fails if
  a module has no licence, or one that is not accepted there. It does not find
  licences that are only in comments of source files. Code or data copied into
  Sky's own source has to be added to the tool by hand.

## Publishing a pre-release

1. Run the Snapshot workflow from `main` with `release` set to the new version,
   such as `v<major>.<minor>.<patch>-rc.<number>`. It must not exist yet, not even as a draft: delete
   the draft of a failed run before you retry.

   ```bash
   gh workflow run release.yml --ref main -f release="$VERSION"
   ```

2. The binaries get that version. The workflow packs them, runs every archive on
   its own system (see [Testing the archives](#testing-the-archives)) and then
   creates a draft release that only maintainers can see. There is no draft if a
   test fails:

   | File                    | Content                                      |
   | ----------------------- | -------------------------------------------- |
   | `sky-<os>-<arch>`       | One program, `sky`, with every tool          |
   | `sky-tools-<os>-<arch>` | One program for each tool, such as `skylint` |
   | `checksums.txt`         | SHA-256 of the archives                      |

   The archives are `.tar.gz` files, and `.zip` files for Windows. Each has
   `LICENSE` and `ThirdPartyNotices.txt`.
   Release the current `main`. GitHub refuses the draft if workflow files differ
   between the built commit and `main`; run the workflow again in that case.
3. Read the results of the test jobs, and try the archive for your own system.
4. Write the release notes and publish the draft. That creates the tag on the
   commit that was built.
5. Put the new version in `docs/website/latest-release.json`. The website shows it
   everywhere. Its checks fail for a pre-release version, or a link to a release of
   Sky, that is written into any other page, except `CHANGELOG.md` and
   `docs/archive`.

## Testing the archives

`.github/workflows/test-release.yml` runs both archives of each platform on a
machine of that platform: Linux and macOS on amd64 and arm64, and Windows. For
each one, `.github/scripts/test-release.sh` checks:

- the checksum, the licences and the version
- every tool on a small project, and that `skyls` starts and shuts down
- the install commands of the installation guide, in PowerShell 5.1 and 7 on
  Windows. The test takes them from the page. It changes the address, the archive
  name and, on Linux, the checksum program, as the guide says.

These jobs run the new programs, so they have no secrets and cannot write. The
draft job checks that it uploads the same files that were packed before the tests.

```bash
# Rehearse a release: build, pack and test main, without a draft.
gh workflow run release.yml --ref main

# Test a published release again.
gh workflow run test-release.yml --ref main -f version="$VERSION"

# Test the archives for this machine. DIR has them and checksums.txt.
.github/scripts/test-release.sh DIR darwin-arm64 "$VERSION"
```

## Running the Snapshot workflow

Run the Snapshot workflow from protected `main`. Leave `ref` as `main` to build
the commit captured by that workflow event, or enter a full lowercase commit SHA
from that commit's first-parent history. Branch names, tags, SHA expressions and
other commits, including ones that entered `main` only through a merge commit's
second parent, are refused before authentication or builds. The selection is
checked against the full history of the captured commit; the check refuses to
run on a shallow clone.

This guarantees that the selected commit was merged to `main`'s first-parent
line, not that it was reviewed: the `main` ruleset requires a pull request but
no approvals, administrators can bypass it, and rebase merges put every commit
of a pull request on that line.

The build job loads the auth and Go setup actions and `tools/notices` from the
workflow's own commit, checked out to `.trusted/`, and checks the selected commit
out into `src/` as sources only, so the selected commit cannot supply code that
the job runs. The
two trees are siblings, workspaces are off (`GOWORK=off`), and the build stops
unless Go uses `src/go.mod`. Builds run on GitHub-hosted runners with the Go
build and module caches in a private scratch directory that is deleted
afterwards. Binaries and checksums are written to that scratch directory too,
outside `src/`, so only files the build produced are uploaded.

These checks decide what the Snapshot workflow on `main` builds with
credentials. They do not decide which sky workflows can obtain credentials; the
octo-sts trust policies in the private module repositories do.

Every platform build and its summary use the same validated commit and version.
Snapshot builds fetch private modules with short-lived authentication into a
fresh module cache; they do not depend on a previous runner's cached sources.
Artifacts include per-platform checksums. Cross-compilation does not establish
native test coverage for each target platform.
