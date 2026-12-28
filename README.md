# Sky

[![CI](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml/badge.svg)](https://github.com/albertocavalcante/sky/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

**Sky is a toolkit for the [Starlark](https://starlark-lang.org/) language.**

Check a script, test a library or step through a function in your editor.
Start with a single `.star` file. No build system is required.

**Starlark comes first.** Bazel and Buck2 are two of the applications that
[embed Starlark](https://github.com/bazelbuild/starlark/blob/master/spec.md).
Each application, or _host_, decides which extra functions are available and
how to find modules. If you embed Starlark in your own application, you can
[teach Sky its names](#what-your-application-adds) too.

[Install](#install) · [Test a helper](#test-an-image-tag-helper) · [Work in your editor](#work-in-your-editor) · [Find callers in Bazel](#find-callers-before-a-rename) · [All tools](#which-tool-do-i-need)

## Catch a typo in an error message

This helper builds a container image name. If the repository name is
empty, a typo in the error path hides the message you meant to show.

```starlark
# image.star
def image_ref(repo, tag = "latest"):
    """Returns the full name of an image."""
    if not repo:
        fail("no repository for tag %s" % tga)
    return "%s:%s" % (repo, tag)
```

[`skycheck`](https://albertocavalcante.github.io/sky/tools/skycheck/) catches
the undefined name `tga` without running the function.

```text
image.star:5:43: error: undefined: tga [undefined]

Found 1 error(s) and 0 warning(s) in 1 file(s)
```

## Install

Follow the link for your terminal to download and verify Sky in a new folder.
The guide runs the expression below without changing your `PATH`.

| Installation guide                                                                                                            | Run it again in the extracted folder            |
| ----------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------- |
| [Windows x64](https://albertocavalcante.github.io/sky/getting-started/installation/#windows-powershell) · PowerShell 5.1 or 7 | `.\sky.exe repl -e '[x * x for x in range(5)]'` |
| [macOS or Linux](https://albertocavalcante.github.io/sky/getting-started/installation/#macos-and-linux) · Bash or Zsh         | `./sky repl -e '[x * x for x in range(5)]'`     |

You should see `[0, 1, 4, 9, 16]`. Stay in the extracted folder and save the
[helper above](#catch-a-typo-in-an-error-message) as `image.star`.

**Windows (PowerShell)**

```powershell
.\sky.exe check image.star
```

**macOS and Linux (Bash or Zsh)**

```bash
./sky check image.star
```

The first check reports `undefined: tga` and exits with code 1. Change `tga`
to `tag` on line 5 and run the check again. You should see
`Checked 1 file(s), no issues found`.

Next, [test the helper](#test-an-image-tag-helper).
If you already have the [separate tools](https://albertocavalcante.github.io/sky/getting-started/installation/#separate-tools),
`skycheck image.star` runs the same check. VS Code needs those tools.

> [!NOTE]
> Sky is **pre-release**. The first check and helper tests work with the
> release. Use a [snapshot](#try-features-on-main) for local Bazel import
> checks and debugging.

Building from source? `skycheck` and the full bundle require private modules.
You can [build the test tools separately](https://albertocavalcante.github.io/sky/getting-started/installation/#build-from-source)
with Go 1.27 or later. `go install …@latest` fails because [`go.mod`](go.mod)
has a `replace` directive.

## Test an image tag helper

Use the [helper above](#catch-a-typo-in-an-error-message) with `tag` on line 5.
To try one input, preload the file in
[`skyrepl`](https://albertocavalcante.github.io/sky/tools/skyrepl/).
For an interactive prompt, omit `-e` and the expression that follows it.

**Windows (PowerShell)**

```powershell
.\sky.exe repl -preload image.star -e "image_ref('team/api', 'v2')"
```

**macOS and Linux (Bash or Zsh)**

```bash
./sky repl -preload image.star -e "image_ref('team/api', 'v2')"
```

Both print `"team/api:v2"`. Keep the single quotes around the two strings
so Windows PowerShell 5.1 passes them through to Starlark.

To catch a change to the default, save a test beside the helper.
[`skytest`](https://albertocavalcante.github.io/sky/tools/skytest/) discovers
the test by its `test_` prefix.

```starlark
# image_test.star
load("image.star", "image_ref")

def test_default_tag():
    assert.eq(image_ref("team/api"), "team/api:latest")
```

Run the test and print its coverage report.

**Windows (PowerShell)**

```powershell
.\sky.exe test -v -coverage -coverprofile cov.json .
.\sky.exe cov cov.json
```

**macOS and Linux (Bash or Zsh)**

```bash
./sky test -v -coverage -coverprofile cov.json .
./sky cov cov.json
```

```text
FILE  image_test.star
PASS  test_default_tag
skytest: coverage written to cov.json

Results: 1 passed, 0 failed, 1 total in 1 file(s)

Coverage Report
===============

Total: 85.7% (6/7 lines)
```

Add `-v` after `cov` to see what the passing test missed. It skipped
line 5, the `fail` call in `image.star`.

| File              | Lines covered |  Coverage |
| ----------------- | ------------: | --------: |
| `image.star`      |           3/4 |       75% |
| `image_test.star` |           3/3 |      100% |
| **Total**         |       **6/7** | **85.7%** |

To see the missed line in your browser, follow the
[HTML report example](https://albertocavalcante.github.io/sky/coverage/getting-started/#open-the-report-in-a-browser).
Recent snapshots can include the code with `-coverage-source`.

An [80% CI threshold](#report-test-results-in-ci) passes because the test
file counts too. To check the error message, append this test to
`image_test.star` and rerun the two coverage commands above.

```starlark
def test_empty_repo():
    assert.fails(lambda: image_ref(""), "no repository for tag latest")
```

Both tests pass. [`skycov`](https://albertocavalcante.github.io/sky/tools/skycov/)
now reports `100.0% (9/9 lines)`, including the test file. That measures lines
executed. Neither test checks an explicit tag like `v2`.

To rerun tests while editing, use `.\sky.exe test --watch .` in PowerShell
or `./sky test --watch .` in Bash or Zsh. Use [fixtures](https://albertocavalcante.github.io/sky/tools/skytest/#fixtures) to
share setup, parameterized tests for a matrix of versions, and snapshots for
large expected outputs. Mocks can record calls to a dependency.

The remaining examples use the [standalone commands](#which-tool-do-i-need).
For the bundle, use the corresponding subcommand from the table. For
example, `skyquery` becomes `.\sky.exe query` in PowerShell or `./sky query`
in Bash or Zsh.

## What your application adds

Suppose your deployment tool gives scripts a `deploy` function. Save this
as `app.star` beside the corrected helper.

```starlark
# app.star
load("image.star", "image_ref")

deploy(image_ref("team/api"))
```

By default, `skycheck` treats this `.star` file as plain Starlark. The
`load` statement introduces `image_ref`, but nothing in the file defines `deploy`.
Describe that function in a [dialect file](https://albertocavalcante.github.io/sky/reference/dialect-files/)
called `deploy.pyi`.

```python
# deploy.pyi
dialect(name = "deploy")

def deploy(image: str): ...
```

```console
$ skycheck app.star
app.star:4:1: error: undefined: deploy [undefined]

Found 1 error(s) and 0 warning(s) in 1 file(s)
$ skycheck --dialect=./deploy.pyi app.star
Checked 1 file(s), no issues found
```

Change `deploy` to `deply` in `app.star` and rerun the second command.
Sky suggests `deploy`. The dialect file tells Sky which names to expect.
Only your application can perform the deployment.

See the [Tilt and Copybara descriptions](dialects/) for larger examples.
For Bazel and Buck2, Sky already knows about project files. A `.bzl` file
can belong to either host. Sky looks for markers such as `.buckconfig`,
or you can select one explicitly with `skycheck --dialect=buck2 file.bzl`.

## Work in your editor

Install the [VS Code extension](editors/code/README.md#installation) (preview)
and put the separate tools on `PATH`, or set their paths in your user settings.
Open the folder with [the two tests](#test-an-image-tag-helper) in a trusted workspace.

1. In `image_test.star`, click the play button in the gutter beside `test_default_tag` to run just that test with `skytest`.
2. In `image.star`, set a breakpoint on [the `return` statement at line 6](docs/images/sky-debug.png). Back in `image_test.star`, right-click the gutter icon and choose **Debug Test**, which uses [`skydap`](https://albertocavalcante.github.io/sky/tools/skydap/) from a [snapshot](#try-features-on-main).
3. Look under **Locals**. The caller passed only `"team/api"`, so `tag` has its default value, `"latest"`.

<picture>
  <source media="(max-width: 600px)" srcset="docs/images/sky-locals.png">
  <img src="docs/images/sky-debug.png" alt="VS Code paused in image_ref on line 6, with test_default_tag in the call stack and tag set to latest">
</picture>

The screenshots show the [VS Code example](editors/code/README.md#debug-a-test),
which calls the same helper in `image.bzl` and uses module docstrings.

[`skyls`](https://albertocavalcante.github.io/sky/lsp/) provides completion, hover,
signature help, diagnostics, formatting, references and rename. Try completing
a name inside `load()`, then jump to its definition. In Buck2 you can follow
labels across local cells.

Sky debugs scripts in its own interpreter. To debug a live build, use
`skydap --attach-buck2` for Buck2 or [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel) for Bazel.

## Find callers before a rename

In a Bazel project, which callers will break if you rename `image_tag` to `image_ref`?
Try it in a **new directory**. Create empty
`MODULE.bazel`, `lib/BUILD` and `app/BUILD` files, then add these two files.

```starlark
# lib/image.bzl
def image_tag(repo):
    return repo + ":latest"
```

Save the caller as `app/defs.bzl`.

```starlark
load("//lib:image.bzl", "image_tag")
REF = image_tag("team/api")
```

Run [`skyquery`](https://albertocavalcante.github.io/sky/tools/skyquery/)
from the directory containing `MODULE.bazel`. The first query finds files
that import the library. The second points to the call on line 2.

```console
$ skyquery 'loadedby("//lib:image.bzl")'
app/defs.bzl
$ skyquery --output=location 'calls(image_tag, //...)'
app/defs.bzl:2: image_tag
```

<details>
<summary>Follow aliases and indirect loads in a larger project</summary>

`calls` matches the written name. It can miss aliases or find unrelated functions.
If `facade/exports.bzl` re-exports the helper as `make`, follow that file’s
importers and search for the name they use.

```bash
skyquery 'loadedby("//facade:exports.bzl")'
skyquery --output=location 'calls(make, //app/...)'
```

For the other direction, `skyquery 'allloads(//app/...)'` lists what
`app` loads directly or indirectly.

</details>

### Check for broken imports after the rename

> [!IMPORTANT]
> Use a [snapshot of `skycheck`](#try-features-on-main) for this step.
> Older releases can report a clean file even with this broken import.
> Only local Bazel files get this check. Buck2 files skip it.

Run `skycheck .` and confirm all five files pass. Rename `image_tag` to
`image_ref` in **`lib/image.bzl` only**. Check the caller again.

```console
$ skycheck app/defs.bzl
app/defs.bzl:1:26: error: file "//lib:image.bzl" does not export symbol "image_tag" (did you mean "image_ref"?) [load-missing-symbol]

Found 1 error(s) and 0 warning(s) in 1 file(s)
```

In `app/defs.bzl`, change both occurrences of `image_tag` to `image_ref` and run `skycheck .`.
All five files should pass again.

Sky checks local Bazel loads for missing files, package boundaries,
visibility and cycles. It also catches some Bzlmod mistakes, such as using a
module’s original name after assigning a different `repo_name`. It does
not fetch external repositories to verify their exports.

## Which tool do I need?

The **Build** column shows when to use a [snapshot from `main`](#try-features-on-main)
instead of the [release](https://github.com/albertocavalcante/sky/releases).
If you installed the single `sky` binary, use the **Bundle** commands.

| Task                                   | Tool                                                     | Bundle      | Build    |
| -------------------------------------- | -------------------------------------------------------- | ----------- | -------- |
| Catch undefined names                  | [`skycheck`](#catch-a-typo-in-an-error-message)          | `sky check` | Release  |
| Test a helper                          | [`skytest`](#test-an-image-tag-helper)                   | `sky test`  | Release  |
| Find untested lines                    | [`skycov`](#test-an-image-tag-helper)                    | `sky cov`   | Release  |
| Try an expression                      | [`skyrepl`](#test-an-image-tag-helper)                   | `sky repl`  | Release  |
| Follow definitions and get completions | [`skyls`](#work-in-your-editor)                          | `sky ls`    | Release  |
| Step through a script or test          | [`skydap`](#work-in-your-editor)                         | `sky dap`   | Snapshot |
| Preview lint fixes                     | [`skylint`](#review-a-patch)                             | `sky lint`  | Release  |
| Check formatting                       | [`skyfmt`](#review-a-patch)                              | `sky fmt`   | Release  |
| Generate library docs                  | [`skydoc`](#document-a-library)                          | `sky doc`   | Release  |
| Report failures and enforce coverage   | [`sky-ci`](#report-test-results-in-ci)                   | `sky ci`    | Release  |
| Find callers and importers             | [`skyquery`](#find-callers-before-a-rename)              | `sky query` | Release  |
| Check local Bazel imports              | [`skycheck`](#check-for-broken-imports-after-the-rename) | `sky check` | Snapshot |

### Try features on main

[Sign in to GitHub](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/download-workflow-artifacts),
open a successful [Snapshot run](https://github.com/albertocavalcante/sky/actions/workflows/release.yml)
on `main` and download the artifact for your platform.
Sky’s [snapshot artifacts](.github/workflows/release.yml) expire after 30 days.

Extract the archive and verify its checksums before installing. On macOS and
Linux, `install -m 0755` also makes the file executable. For example, on
Apple silicon, run these commands in the extracted directory.

```bash
shasum -a 256 -c checksums-darwin-arm64.txt &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 0755 skycheck-darwin-arm64 "$HOME/.local/bin/skycheck"
```

Put `$HOME/.local/bin` on your `PATH` and repeat the install step for each
tool you need. For the bundle, install `sky_full-<os>-<arch>` as `sky`.
The snapshot’s `sky-<os>-<arch>` is only a launcher. On Windows, keep `.exe`.

## Working alongside Bazel tools

You can keep using Buildifier to format a `.bzl` file and use Sky to test
what a function in it returns. Sky’s [host stubs](examples/skytest-bazel/)
can stand in for names like `rule` in a test. To check which actions a rule
registers, run it in Bazel. [Sky’s interpreter can behave differently](https://github.com/albertocavalcante/sky/issues/500).

| If you need…                                             | Use                                                                                                                       |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| A target browser and build commands in VS Code           | [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel)                                                        |
| Exact Buildifier formatting or Bazel lint alone          | [Buildifier](https://github.com/bazel-contrib/buildtools/tree/main/buildifier)                                            |
| Scripted changes to many BUILD targets                   | [Buildozer](https://github.com/bazel-contrib/buildtools/tree/main/buildozer)                                              |
| Bazel type inference across files                        | [starpls](https://github.com/withered-magic/starpls)                                                                      |
| Dependencies between targets after macros run            | [`bazel query`](https://bazel.build/query/language)                                                                       |
| Tests of a rule’s actions and providers                  | [rules_testing](https://github.com/bazelbuild/rules_testing) or [Bazel analysis tests](https://bazel.build/rules/testing) |
| Reference docs for Bazel rules, attributes and providers | [Stardoc](https://github.com/bazelbuild/stardoc)                                                                          |

## Review a patch

- **[`skylint`](https://albertocavalcante.github.io/sky/tools/skylint/)** applies
  Buildifier warnings for Bazel files and a smaller set for other dialects.
  After the typo fix, `skylint image.star` still warns about
  the missing module docstring. The existing docstring describes the function.
  Preview available fixes with `skylint --fix --diff image.star`. This warning
  needs a description from you.
- **[`skyfmt`](https://albertocavalcante.github.io/sky/tools/skyfmt/)** prints
  formatted code by default. Use `skyfmt -d image.star` for a diff, `-w` to write
  or `--check` in CI. The default uses Buildtools. Try `-engine=compare` to
  compare it with Sky’s experimental formatter without writing changes.
  Projects that require exact Buildifier output should check the
  [formatting differences](https://albertocavalcante.github.io/sky/tools/skyfmt/#compatibility-with-buildifier).

Both `skycheck` and `skylint` support JSON and SARIF reports for automation.
They overlap on unused names. Only the linter offers automatic fixes.

## Document a library

**[`skydoc`](https://albertocavalcante.github.io/sky/tools/skydoc/)** reads one
file at a time. Run `skydoc image.star` for Markdown with the function signature,
default tag and docstring, or use `skydoc -format json image.star` for a custom site.

## Report test results in CI

**[`sky-ci`](https://albertocavalcante.github.io/sky/tools/sky-ci/)** turns
test results into annotations and summaries. To enforce a line coverage
threshold, run this in Bash beside [`image_test.star`](#test-an-image-tag-helper).

```bash
set -o pipefail
skytest -json -coverage -coverprofile cov.json . |
  sky-ci -coverage-file cov.json -coverage-threshold 90
```

The [coverage breakdown](#test-an-image-tag-helper) includes the tests.
With just the first test, 85.7% fails the 90% threshold. With both tests,
all nine lines run and the check passes.

`pipefail` keeps a failure in either command visible. For GitHub annotations without `sky-ci`,
use `skytest -github .`. For JUnit XML, use `skytest -junit .`. See the
[Sky test action](sky-action/README.md).

## Further reading

- [Tool guides](https://albertocavalcante.github.io/sky/tools/overview/) and [project configuration](https://albertocavalcante.github.io/sky/reference/config-schema/)
- [Native and WebAssembly plugins](https://albertocavalcante.github.io/sky/plugins/) for adding a command such as a team-specific policy check. Native plugins run with your user permissions.
- [Troubleshooting](https://albertocavalcante.github.io/sky/getting-started/troubleshooting/), [contributing](CONTRIBUTING.md) and [reporting a security issue](SECURITY.md)

If Sky reports a surprising result, [open an issue](https://github.com/albertocavalcante/sky/issues/new)
with the command, version, expected result and smallest example you can share.

## Acknowledgements

A special thank you to [Shashank Bharadwaj](https://github.com/bshashank)
for first sparking my interest in Starlark.

Thank you to [Alan Donovan](https://github.com/adonovan) for his contributions
to Starlark’s design and implementation. His
[GothamGo 2017 talk on implementing Skylark in Go](https://www.youtube.com/watch?v=9P_YKVhncWI&t=9s)
was an important inspiration for Sky.

Thank you to [Laurent Le Brun](https://github.com/laurentlb) for helping
design Starlark and making it easier to learn. His work includes
[starlark-lang.org](https://github.com/laurentlb/starlark-lang.org),
[Try Starlark](https://github.com/laurentlb/try-starlark) for running code
in a browser and [awesome-starlark](https://github.com/laurentlb/awesome-starlark)
for discovering what people build with the language.

### What Sky uses

- Sky uses the formatting and warning libraries from
  [Bazel Buildtools](https://github.com/bazel-contrib/buildtools) that power
  [Buildifier](https://github.com/bazel-contrib/buildtools/tree/main/buildifier).
- Testing, coverage and debugging run on an
  [interpreter fork](https://github.com/albertocavalcante/starlark-go-x)
  based on [Starlark in Go](https://github.com/google/starlark-go#credits),
  written by [Alan Donovan](https://github.com/adonovan) and
  [Jay Conrod](https://github.com/jayconrod).
- [Bazel for VS Code](https://github.com/bazel-contrib/vscode-bazel) supplied
  the [Starlark grammar and starting point for Sky’s language configuration](editors/code/syntaxes/VENDOR.md).
  The grammar traces back to [MagicPython](https://github.com/MagicStack/MagicPython).
- Sky adapts descriptions of built-in functions and rules from
  [Bazel](https://github.com/bazelbuild/bazel) and
  [starpls](https://github.com/withered-magic/starpls). Sky generates its
  Language Server Protocol types from Microsoft’s
  [vscode-languageserver-node](https://github.com/microsoft/vscode-languageserver-node).

### Starlark in the community

Thanks also to the people behind stardbg, starlark-rust, Aspect CLI,
Buildozer, Tilt’s starlark-lsp, JetBrains’ Hirschgarten and Stack Build’s
Bazel extension. [See how these projects use Starlark](docs/starlark-community.md)
to extend a CLI, debug builds or support other editors.

Licensed under [Apache 2.0](LICENSE).
