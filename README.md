# Sky

[![CI](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml/badge.svg)](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

**Find callers, catch broken imports and test Starlark helpers without starting a build.**

Sky is a set of command-line tools, a language server and a debugger for
[Starlark](https://starlark-lang.org/). You can use them independently in Bazel,
Buck2 and plain Starlark projects, or [describe another host](#other-starlark-dialects).

> [!NOTE]
> Sky is **pre-release**. This guide follows `main`. Commands, settings and output
> can change. [Choose a download](#install) before trying the examples.

## Which tool do I need?

| If you want to…                           | Start with                                                           | What you learn                                                  |
| ----------------------------------------- | -------------------------------------------------------------------- | --------------------------------------------------------------- |
| Review a change to a shared macro         | [`skyquery` and `skycheck`](#before-you-rename-a-macro)              | Who loads it, where it’s called and which imports broke         |
| Check a helper’s behavior                 | [`skyrepl`, `skytest` and `skycov`](#test-an-image-tag-helper)       | What an expression returns and which lines your tests missed    |
| Review a patch before committing          | [`skylint` and `skyfmt`](#review-a-patch)                            | Which warnings have fixes and what formatting would change      |
| Explore a codebase in your editor         | [`skyls` and `skydap`](#work-in-your-editor)                         | Where a name comes from and what value it has at a breakpoint   |
| Publish a library or check a pull request | [`skydoc` and `sky-ci`](#document-a-library-and-report-test-results) | What callers can pass and whether tests meet your coverage goal |

Already using **Buildifier** for Bazel? Keep it for formatting and lint.
Try `skycheck` first for name and import errors, or `skytest` if you maintain
helpers that choose versions, merge flags or construct paths.

## Install

Download a [release](https://github.com/albertocavalcante/sky/releases) for
Linux, macOS or Windows. Follow the [installation and verification guide](https://albertocavalcante.github.io/sky/getting-started/installation/)
and put the programs on your `PATH`.

- **Separate tools** (`sky-tools-<os>-<arch>`) match the commands below and the
  VS Code extension’s default executable names.
- **One executable** (`sky-<os>-<arch>`) runs the same tools as subcommands.
  Use `sky check` for `skycheck`, `sky test` for `skytest` and `sky ci` for `sky-ci`.
  Run `sky help` for the [command list](https://albertocavalcante.github.io/sky/tools/sky/).
- **Snapshots** let you try features on `main`. If your release lacks the debugger
  or workspace checks, pick a recent successful [Snapshot run](https://github.com/albertocavalcante/sky/actions/workflows/release.yml)
  and download the artifact for your platform. Verify its checksums before
  renaming the tools. For example, rename `skycheck-linux-amd64` to `skycheck`.
  To use the bundle, rename `sky_full-<os>-<arch>` to `sky` instead of installing
  the individual tools. Keep the `.exe` extension on Windows.

<details>
<summary>Build a subset from source with Go 1.27 or later</summary>

```bash
git clone https://github.com/albertocavalcante/sky.git
cd sky
go build -o bin/ ./cmd/sky ./cmd/skytest ./cmd/skycov ./cmd/sky-ci ./cmd/skyrepl ./cmd/skydap
```

This builds a launcher that finds tools next to it or on `PATH`. The full
bundle and the other tools, including `skycheck`, require access to private
modules. Use the downloads for those. `go install …@latest` fails because
[`go.mod`](go.mod) has a `replace` directive.

</details>

## Test an image tag helper

Save this as `image.bzl` in an empty directory. The helper defaults to
`latest`. There’s a typo in the error message for an empty repository name.

```starlark
# image.bzl
def image_ref(repo, tag = "latest"):
    """Returns the full name of an image."""
    if not repo:
        fail("no repository for tag %s" % tga)
    return "%s:%s" % (repo, tag)
```

[`skycheck`](https://albertocavalcante.github.io/sky/tools/skycheck/) finds the
undefined name without executing the function. A warning alone gives exit code 2.

```console
$ skycheck image.bzl
image.bzl:5:43: warning: undefined: tga [unknown-name]

Found 0 error(s) and 1 warning(s) in 1 file(s)
```

Change `tga` to `tag`. To try one input, preload the file in
[`skyrepl`](https://albertocavalcante.github.io/sky/tools/skyrepl/).
Omit `-e` for an interactive prompt.

```console
$ skyrepl -preload image.bzl -e 'image_ref("team/api", "v2")'
"team/api:v2"
```

To catch a change to the default, save a test beside the helper.
[`skytest`](https://albertocavalcante.github.io/sky/tools/skytest/) discovers
the function without a `BUILD` target.

```starlark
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

`skycov -v cov.json` shows what the passing test missed in `image.bzl` —
line 5, the `fail` call. Append this test to `image_test.star` and rerun both
commands to check the message itself.

```starlark
def test_empty_repo():
    assert.fails(lambda: image_ref(""), "no repository for tag latest")
```

Both tests pass. [`skycov`](https://albertocavalcante.github.io/sky/tools/skycov/)
now reports `100.0% (9/9 lines)`, including the test file. That measures lines
executed. Neither test checks an explicit tag like `v2`.

For a larger suite, use `skytest --watch .` while editing. Use [fixtures](https://albertocavalcante.github.io/sky/tools/skytest/#fixtures) to
share setup, parameterized tests for a matrix of versions, and snapshots for
large expected outputs. Mocks can record calls to a dependency.

Sky runs tests in a Go interpreter. [Host stubs](examples/skytest-bazel/)
can let a file containing `rule()` load so you can test its helpers. They
cannot tell you which actions Bazel registers. Use
[rules_testing](https://github.com/bazelbuild/rules_testing) or
[analysis tests](https://bazel.build/rules/testing) for actions and providers.
Run the build too, since [interpreter behavior can differ](https://github.com/albertocavalcante/sky/issues/500).

## Before you rename a macro

Suppose you want to rename `image_tag` to `image_ref` in `lib/image.bzl`.
Run [`skyquery`](https://albertocavalcante.github.io/sky/tools/skyquery/) from
the root to find the files to review.

```bash
skyquery 'loadedby("//lib:image.bzl")'           # Direct importers
skyquery --output=location 'calls(image_tag, //...)'
skyquery 'allloads(//app/...)'                   # Direct and indirect loads
```

`calls` matches the written name. It can miss a call through an alias or
find an unrelated function with the same name. Check the importers too.
Use [`bazel query`](https://bazel.build/query/language) for dependencies
between targets after macros run.

After the rename, run `skycheck .`. For example, in a repository with
`MODULE.bazel`, `app/BUILD` and `lib/BUILD`, a caller that still says
`load("//lib:image.bzl", "image_tag")` gets a suggestion.

```console
$ skycheck app/defs.bzl
app/defs.bzl:1:26: error: file "//lib:image.bzl" does not export symbol "image_tag" (did you mean "image_ref"?) [load-missing-symbol]

Found 1 error(s) and 0 warning(s) in 1 file(s)
```

Sky checks local Bazel loads for missing files and symbols, package boundaries,
visibility and cycles. It also catches some Bzlmod mistakes, such as using a
module’s original name after assigning a different `repo_name`. It does
not fetch external repositories to verify their exports.

## Review a patch

- **[`skylint`](https://albertocavalcante.github.io/sky/tools/skylint/)** applies
  Buildifier warnings for Bazel files and a smaller set for other dialects.
  After the typo fix, `skylint image.bzl` still warns about
  the missing module docstring. The existing docstring describes the function.
  Preview available fixes with `skylint --fix --diff image.bzl`. This warning
  needs a description from you.
- **[`skyfmt`](https://albertocavalcante.github.io/sky/tools/skyfmt/)** prints
  formatted code by default. Use `skyfmt -d image.bzl` for a diff, `-w` to write
  or `--check` in CI. The default uses Buildtools. Try `-engine=compare` to
  compare it with Sky’s experimental formatter without writing changes.
  Projects that require exact Buildifier output should check the
  [formatting differences](https://albertocavalcante.github.io/sky/tools/skyfmt/#compatibility-with-buildifier).

Both `skycheck` and `skylint` support JSON and SARIF reports for automation.
They overlap on unused names. Only the linter offers automatic fixes.

## Work in your editor

The [VS Code extension](editors/code/README.md) is a preview. Install the
separate tools you need on `PATH` or set their paths in your user settings.

- **[`skyls`](https://albertocavalcante.github.io/sky/lsp/)** provides completion,
  hover, signature help, diagnostics, formatting, references and rename in
  editors that support the Language Server Protocol. Try completing a symbol
  inside `load()`, then jump to its definition. In Buck2, you can follow
  labels across local cells. For Bazel type inference across files, also
  consider [starpls](https://github.com/withered-magic/starpls).
- **[`skydap`](https://albertocavalcante.github.io/sky/tools/skydap/)** lets you
  step through a script or test. Set a breakpoint inside `image_ref` and choose
  **Debug Test** above `test_default_tag` to inspect `tag`. **Run Test** uses
  `skytest`. Native debugging runs in Sky’s interpreter. For a live Buck2
  daemon, use `skydap --attach-buck2`. For live Bazel debugging, use [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel).

## Other Starlark dialects

A `.bzl` file can belong to Bazel or Buck2. Sky looks for project markers
such as `.buckconfig`. Hover over a builtin to see why Sky chose a dialect,
or use `skycheck --dialect=buck2 file.bzl` to make the choice explicit.

For Tilt, Copybara or an in-house host, a [dialect file](https://albertocavalcante.github.io/sky/reference/dialect-files/)
describes the names and signatures the host supplies. For example, copy
[`dialects/`](dialects/) into your project and put `git.destinaton()` on the
first line of `copy.bara.sky`.

```console
$ skycheck --dialect=dialects/copybara.pyi copy.bara.sky
copy.bara.sky:1:5: error: undefined: git.destinaton (did you mean git.destination?) [undefined]
```

A dialect file helps Sky check names. You still need Copybara to run a migration.

## Document a library and report test results

**[`skydoc`](https://albertocavalcante.github.io/sky/tools/skydoc/)** reads one
file at a time. Run `skydoc image.bzl` for Markdown with the function signature,
default tag and docstring, or add `-format json` for a custom site.
Use [Stardoc](https://github.com/bazelbuild/stardoc) for Bazel rules,
attributes and providers.

**[`sky-ci`](https://albertocavalcante.github.io/sky/tools/sky-ci/)** turns
test results into annotations and summaries. To enforce a line coverage
threshold, run this in Bash in the example directory.

```bash
set -o pipefail
skytest -json -coverage -coverprofile cov.json . |
  sky-ci -coverage-file cov.json -coverage-threshold 90
```

With only the first test, the job fails at 85.7% even though the test passes.
With both tests, it passes. `pipefail` keeps a failure in either command visible.
For JUnit XML alone, use `skytest -junit .`. For GitHub Actions, see the
[Sky test action](sky-action/README.md).

## Further reading

- [Tool guides](https://albertocavalcante.github.io/sky/tools/overview/) and [project configuration](https://albertocavalcante.github.io/sky/reference/config-schema/)
- [Native and WebAssembly plugins](https://albertocavalcante.github.io/sky/plugins/) for adding a command such as a team-specific policy check. Native plugins run with your user permissions.
- [Troubleshooting](https://albertocavalcante.github.io/sky/getting-started/troubleshooting/), [contributing](CONTRIBUTING.md) and [reporting a security issue](SECURITY.md)

## Acknowledgements

Thank you to the maintainers and contributors of these projects.

- [Bazel Buildtools](https://github.com/bazel-contrib/buildtools) maintains
  [Buildifier](https://github.com/bazel-contrib/buildtools/tree/main/buildifier)
  and [Buildozer](https://github.com/bazel-contrib/buildtools/tree/main/buildozer)
  for formatting, linting and editing BUILD files. Sky uses the same formatting
  and warning libraries as Buildifier. Try Buildozer for scripted edits across many targets.
- [Starlark in Go](https://github.com/google/starlark-go) is the foundation
  of the [interpreter fork](https://github.com/albertocavalcante/starlark-go-x)
  Sky uses for testing, coverage and debugging.
- [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel) supplied
  the [Starlark grammar and starting point for Sky’s language configuration](editors/code/syntaxes/VENDOR.md).
  The grammar traces back to [MagicPython](https://github.com/MagicStack/MagicPython).
- Sky adapts descriptions of built-in functions and rules from
  [Bazel](https://github.com/bazelbuild/bazel) and
  [starpls](https://github.com/withered-magic/starpls). Sky generates its
  Language Server Protocol types from Microsoft’s
  [vscode-languageserver-node](https://github.com/microsoft/vscode-languageserver-node).

Thanks also to the teams building Starlark support in other editors and tools.

- [Tilt’s starlark-lsp](https://github.com/tilt-dev/starlark-lsp) powers the
  Tiltfile extension for VS Code and lets hosts supply their own built-ins.
- [JetBrains’ Hirschgarten](https://github.com/JetBrains/hirschgarten) brings
  Starlark highlighting, navigation and debugging to IntelliJ IDEA through its Bazel plugin.
- [Stack Build’s Bazel extension](https://github.com/stackb/bazel-stack-vscode)
  lets VS Code users follow Bazel labels and debug Starlark during a build.

Licensed under [Apache 2.0](LICENSE).
