# Sky

[![CI](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml/badge.svg)](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

**Check, test and search Starlark code without starting a build.**

[Starlark](https://starlark-lang.org/) is the language of Bazel, Buck2, Tilt and
Copybara files. Those files grow into real code, with helpers, branches and shared
libraries. Often the only way to find out that a change broke one is to run the build.

Sky is a set of command-line tools, and an editor server, that read those files
directly.

> [!WARNING]
> **Sky is pre-release software.** Commands, flags, output and configuration can
> change without notice. The [published release](#install) is also much older than
> `main`, which this page describes.

## What it looks like

This helper has a typo in its error message:

```python
# image.bzl
def image_ref(repo, tag = "latest"):
    """Returns the full name of an image."""
    if not repo:
        fail("no repository for tag %s" % tga)
    return "%s:%s" % (repo, tag)
```

`skycheck` finds it without running anything:

```console
$ skycheck image.bzl
image.bzl:5:43: warning: undefined: tga [unknown-name]

Found 0 error(s) and 1 warning(s) in 1 file(s)
```

Bazel reports this too, but only once a build or query loads the file. buildifier
does not report undefined names.

Once it is fixed, a test is one function in one file. It needs no `BUILD` target:

```python
# image_test.star
load(":image.bzl", "image_ref")

def test_default_tag():
    assert.eq(image_ref("team/api"), "team/api:latest")
```

```console
$ skytest -v -coverage -coverprofile cov.json .
FILE  image_test.star
PASS  test_default_tag
skytest: coverage written to cov.json

Results: 1 passed, 0 failed, 1 total in 1 file(s)

$ skycov cov.json
Coverage Report
===============

Total: 85.7% (6/7 lines)
```

`skycov -v` names the line that never ran: line 5, the `fail` that had the typo.

## Which tool do I need?

Each tool answers one question, so a hook or CI job can run only the one it needs.
`sky` runs them all as subcommands: `sky check` is `skycheck`.

| Your question                                                                  | Tool       | Why not what I already have?                                                                                                                                                               |
| ------------------------------------------------------------------------------ | ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Does it use a name that does not exist, or syntax that Bazel or Buck2 rejects? | `skycheck` | buildifier does not report undefined names, and `starpls check` is made for Bazel projects. `skycheck` reads one file at a time, so it does not check that a loaded file or symbol exists. |
| Does it follow good practice?                                                  | `skylint`  | Runs buildifier's own warnings, and adds SARIF output and a config file shared with the other tools.                                                                                       |
| Is it formatted?                                                               | `skyfmt`   | Built on buildifier's formatter. If buildifier works for you, keep it.                                                                                                                     |
| Does my helper return the right value?                                         | `skytest`  | Bazel's unit tests need test rules and `BUILD` targets. Here you write a function.                                                                                                         |
| Which lines do my tests miss?                                                  | `skycov`   | Reports line coverage of the Starlark code itself, as text, HTML, LCOV or Cobertura.                                                                                                       |
| Who calls this macro, and who loads it?                                        | `skyquery` | `bazel query` sees targets after macros have run. `grep` also matches comments and strings. This searches the source for calls by name.                                                    |
| What does this library offer?                                                  | `skydoc`   | Turns docstrings into Markdown or JSON without a Bazel setup. Only functions get full docs for now.                                                                                        |
| Can I see all this while I type?                                               | `skyls`    | Shows `skycheck` and `skylint` results in the editor, for Bazel and for other dialects.                                                                                                    |
| What does this expression do?                                                  | `skyrepl`  | An interactive prompt that can preload your files.                                                                                                                                         |
| Which test failed in this pull request?                                        | `sky-ci`   | Turns `skytest` results into annotations, a job summary and a coverage gate. For annotations alone, `skytest -github` is enough; for JUnit, use `skytest -junit`.                          |

`skycheck`, `skycov`, `skyls`, `skyrepl` and `sky-ci` are the newest and least settled.
The [tool guides](https://albertocavalcante.github.io/sky/tools/overview/) cover
each one.

### `skycheck` or `skylint`?

`skycheck` looks for undefined names, unused code and rejected syntax. `skylint`
runs buildifier's warnings: style, deprecated APIs and some likely bugs, a few of
which it can fix. They overlap on unused code. If you already run buildifier, you
have most of `skylint`, so add `skycheck` first.

### Is `skytest` useful day to day?

Yes, if your macros and rules contain logic: building names and paths, choosing
versions, merging flags, validating input. Put that logic in plain functions and
test those. `skytest --watch` reruns them as you edit.

It does not run rule implementations. Files that call `rule()` or `native` load
with [stubs](https://albertocavalcante.github.io/sky/tools/skytest/#host-stubs);
the [example](examples/skytest-bazel/) shows how.

### Not only Bazel

The same tools work on Copybara, Tilt and your own Starlark dialect. A
[dialect file](https://albertocavalcante.github.io/sky/reference/dialect-files/)
lists the names your host program provides. Without one, `skycheck` reports those
names as undefined; with one, it catches mistakes in them. Sky's
[`dialects/`](dialects/) has files for Copybara and Tilt to copy:

```console
$ skycheck --dialect=dialects/copybara.pyi copy.bara.sky
copy.bara.sky:6:23: error: undefined: git.destinaton (did you mean git.destination?) [undefined]
```

## When to use something else

| You want                                 | Use                                                                                                                                                        |
| ---------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Only formatting and lint for Bazel files | [buildifier](https://github.com/bazel-contrib/buildtools/tree/main/buildifier), which is stable and widely used                                            |
| Bazel types and API help                 | [starpls](https://github.com/withered-magic/starpls), which infers types and knows Bazel's API better than `skyls`, in the editor and with `starpls check` |
| Docs for rules, attributes and providers | [Stardoc](https://github.com/bazelbuild/stardoc); `skydoc` [does not show them yet](https://github.com/albertocavalcante/sky/issues/517)                   |
| Tests of a rule's actions and providers  | [rules_testing](https://github.com/bazelbuild/rules_testing) or Skylib's [analysistest](https://bazel.build/rules/testing)                                 |
| The real target graph                    | [`bazel query`](https://bazel.build/query/language)                                                                                                        |

One more limit: `skytest` runs code with the Go implementation of Starlark, and
Bazel uses its own. A few operations
[behave differently](https://github.com/albertocavalcante/sky/issues/500), so a
passing test does not replace a build.

## Install

| Option       | What you get                                                                                                                                                                                                                                                           |
| ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Snapshot** | All tools, built from `main` for Linux, macOS and Windows. Open a successful [Snapshot run](https://github.com/albertocavalcante/sky/actions/workflows/release.yml) and download the artifact. Artifacts expire after 30 days, and you need to be signed in to GitHub. |
| **Release**  | [`v0.1.0-rc.1`](https://github.com/albertocavalcante/sky/releases/tag/v0.1.0-rc.1), from February 2026. It has no `skycov` or `sky-ci`, and lacks many current flags.                                                                                                  |
| **Source**   | `sky`, `skytest`, `skycov`, `sky-ci` and `skyrepl` build from a public clone with Go 1.27 or later. The other tools depend on modules that are still private.                                                                                                          |

```bash
git clone https://github.com/albertocavalcante/sky.git
cd sky
go build -o bin/ ./cmd/sky ./cmd/skytest ./cmd/skycov ./cmd/sky-ci ./cmd/skyrepl
```

This `sky` only runs the tools you have installed next to it or on your `PATH`.
`go install …@latest` does not work, because `go.mod` has a `replace` directive.
The [installation guide](https://albertocavalcante.github.io/sky/getting-started/installation/)
explains how to verify a download.

## Next steps

- **Try it:** [quick start](https://albertocavalcante.github.io/sky/getting-started/quick-start/)
- **Run it in CI:** [GitHub Action](sky-action/README.md)
- **Use it in your editor:** [VS Code extension](editors/code/README.md) or [any LSP client](https://albertocavalcante.github.io/sky/lsp/)
- **Add your own command:** [plugins](https://albertocavalcante.github.io/sky/plugins/)
- **Stuck:** [troubleshooting](https://albertocavalcante.github.io/sky/getting-started/troubleshooting/)
- **Contribute or report a problem:** [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md)

Licensed under [Apache 2.0](LICENSE).
