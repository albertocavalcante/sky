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

## Lint rules in archives

Archives built by the current workflow include project bans and required
arguments. Before uploading a snapshot, the workflow checks the dependencies
of both linter builds. It refuses a selected revision that still links the
executable lint check runner, even if that revision ignores the Go build tag.
Both the standalone linter and the bundled command omit the experimental
[Starlark check runner](skylint-checks.md). They report an error if the selected
configuration declares an executable check. Starlark configuration files can
still run. The archive test checks both the supported policies and the error.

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

## Releasing

Follow the steps in this order. **Only the owner decides to publish, and to change
or delete a published release.** The rest anyone with write access can do, also
deleting a draft.

```mermaid
flowchart LR
  B[1 Before] --> D[2 Draft] --> T[3 Test] --> N[4 Notes] --> P[5 Publish]
  P --> W[6 Docs] --> C[7 Check]
  T -->|problem| F[fix on main] --> B
  C -->|problem| X[bad release]
```

The commands run in a checkout of the current `main` and use these variables. Versions look like
`v<major>.<minor>.<patch>-rc.<number>`; the workflow refuses others.

```bash
REPO=albertocavalcante/sky
gh release list --repo "$REPO" # the next number after the last release
VERSION=v...
```

### 1. Before

- [ ] CI of the last commit on `main` is green, and no
      [open issue](https://github.com/albertocavalcante/sky/issues) has to be fixed
      first.
- [ ] A rehearsal passes. It builds, packs and tests `main`, and drafts nothing:

  ```bash
  gh workflow run release.yml --repo "$REPO" --ref main
  gh run list --repo "$REPO" --workflow release.yml --event workflow_dispatch
  ```

- [ ] The installation guide on `main` fits the new archives. The rehearsal runs its
      commands, so if names or commands changed, change the guide first. The release
      test of that pull request then fails, because it runs the new commands on the
      last release. Ask the owner before you merge over it. Merge it just before the
      draft: until step 6, the website shows the new commands with the old release.

- [ ] `CHANGELOG.md` is complete. Read the commits since the last release for what
      users notice and nobody wrote down. Then rename **Unreleased** to
      `<version> (<date>)`, add the download and comparison links as in the older
      entries, and put a new, empty **Unreleased** above it. Merge that.

### 2. Draft

Release the current `main`; the workflow refuses an older commit. GitHub refuses the
draft if workflow files differ between the built commit and `main`; run the workflow
again in that case.

```bash
gh workflow run release.yml --repo "$REPO" --ref main -f release="$VERSION"
```

The binaries get that version. The workflow packs them, runs every archive on its
own system (see [Testing the archives](#testing-the-archives)), signs an
[attestation](#attestations) for them, and then creates a draft that only maintainers
can see. There is no draft if one of these steps fails. If a machine was the reason,
run the failed job again; else fix it on `main` and start over.

| File                    | Content                                      |
| ----------------------- | -------------------------------------------- |
| `sky-<os>-<arch>`       | One program, `sky`, with every tool          |
| `sky-tools-<os>-<arch>` | One program for each tool, such as `skylint` |
| `checksums.txt`         | SHA-256 of the archives                      |

The archives are `.tar.gz` files, and `.zip` files for Windows. Each has `LICENSE`
and `ThirdPartyNotices.txt`.

The version must not exist yet, not even as a draft. To retry, delete the old draft
first. This deletes only a draft:

```bash
[ "$(gh release view "$VERSION" --repo "$REPO" --json isDraft --jq .isDraft)" = true ] &&
  gh release delete "$VERSION" --repo "$REPO"
```

### 3. Test

- [ ] The five test jobs of the run passed.
- [ ] Download the archive for your own system from the draft, and use it on a real
      project: format, lint, run the tests, open a file in the editor.

  ```bash
  gh release download "$VERSION" --repo "$REPO" --dir draft --clobber
  ```

- [ ] The attestation of every file is found and names the release workflow, `main`
      and the commit of the draft:

  ```bash
  COMMIT=$(gh release view "$VERSION" --repo "$REPO" --json targetCommitish --jq .targetCommitish)
  for file in draft/*; do
    gh attestation verify "$file" --repo "$REPO" \
      --signer-workflow "$REPO/.github/workflows/release.yml" --source-ref refs/heads/main \
      --source-digest "$COMMIT" --deny-self-hosted-runners || echo "FAILED: $file"
  done
  ```

### 4. Notes

Start from the entry in the changelog:

```bash
awk -v entry="## $VERSION " 'index($0, entry) == 1 { on = 1; next } /^## / { on = 0 } on' \
  CHANGELOG.md >notes.md
test -s notes.md || echo "no entry for $VERSION"
```

Put above it a warning that this is a pre-release, the table of archives, and a link
to the [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/).
Keep it short, and say what was not tested. The notes of the last release show the
form. Then:

```bash
gh release edit "$VERSION" --repo "$REPO" --notes-file notes.md
```

### 5. Publish

Needs the yes of the owner for this version. Publishing creates the tag on the
commit that was built.

```bash
gh release edit "$VERSION" --repo "$REPO" --draft=false
```

### 6. Docs

- [ ] Put the version in `docs/website/latest-release.json` and merge that. The
      website shows it everywhere, and the pull request runs the published files on
      every system. The checks of the website fail for a pre-release version,
      or a link to a release of Sky, that is written into any other page, except
      `CHANGELOG.md`.

### 7. Check

- [ ] The release is a pre-release and has 11 files, and the last two lines are the
      same commit: the one that was built, and the one of the tag.

  ```bash
  gh release view "$VERSION" --repo "$REPO" --json isPrerelease,assets,targetCommitish \
    --jq '.isPrerelease, (.assets | length), .targetCommitish'
  gh api "repos/$REPO/commits/$VERSION" --jq .sha
  ```

- [ ] The [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/)
      shows the new version, and its commands work on your machine.
- [ ] Remove `draft/` and `notes.md`.

### A bad release

**First, stop new installs of it**, unless only the notes are wrong: revert the pull
request of step 6, and the change of the guide in step 1 if there was one. The website
then names the last good version again. That needs no permission. Then tell the owner.

| Problem                                          | What the owner decides                                                                                                       |
| ------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------- |
| A tool is broken                                 | A warning at the top of the notes, with what to use instead. Fix `main` and release the next number                          |
| It can harm users: data loss, a leak, a bad file | Whether to delete the release. Its files are then gone, but people keep their copies. Warn them in the notes of the next one |
| Only the notes are wrong                         | The corrected notes. The files and the website stay as they are                                                              |

A mistake in a draft is not a bad release: delete the draft, fix `main` and use the
same version again.

Never replace a file of a published release and never move its tag: people may have
the old file, and its checksum would look like an attack. Deleting a release leaves
its tag, so its number cannot be used again.

Afterwards, write a test in `.github/scripts/test-release.sh` that would have found
it, if one is possible.

## Testing the archives

The Snapshot workflow tests the archives from protected `main` every Monday
and on pushes that change the dispatcher, packaging, archive tests or install
guide. Other pushes still build the binaries. A manual run also tests the
archives. Only a manual run with a release version can create a draft.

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

## Attestations

The `attest` job of `release.yml` signs a statement for each file of a release: this
workflow made it, in this repository, from this commit. The
[installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/)
shows how users check it.

- **Only for releases.** A rehearsal signs nothing, so it does not test this job.
- **Public and permanent.** The statement goes into a public log, also for a draft
  that is deleted later.
- **Keep the build on GitHub's runners.** The statement is only worth as much as the
  machine that built the file, and it names only the machine of the `attest` job.
  `--deny-self-hosted-runners` therefore does not notice when `build` or `package`
  move to another machine. The review of a change has to.
- It says where a file comes from, not that it is safe. It does not replace the
  signatures that macOS and Windows look for.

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
