# Security Policy

Sky is pre-1.0 software. Plugins, the language server and coverage
instrumentation are still changing.

## Reporting a vulnerability

Do not put details of a vulnerability in a public issue or pull request.

1. Open [a private report](https://github.com/albertocavalcante/sky/security/advisories/new)
   (**Report a vulnerability** on the repository's security tab). You need a GitHub account.
2. If GitHub does not offer that, private reporting is not enabled. Open a
   public issue that only asks for a private contact, with no details. This is
   [GitHub's advice](https://docs.github.com/en/code-security/security-advisories/guidance-on-reporting-and-writing-information-about-vulnerabilities/privately-reporting-a-security-vulnerability)
   for that case.

In the private report, include:

- The commit hash or version.
- Steps to reproduce, with the input files, config or plugin manifest.
- What you expected and what happened.

## Supported versions

Fixes go to `main`. The [pre-releases](https://github.com/albertocavalcante/sky/releases)
are not updated. A newer build comes from a
[Snapshot workflow run](https://github.com/albertocavalcante/sky/actions/workflows/release.yml)
(artifacts expire) or from building from source, which for most tools needs
[private modules](CONTRIBUTING.md#what-builds-without-private-access).

## What Sky runs

Treat a repository you do not trust like any other code. Some Sky commands run
files from it, and none of them is a security sandbox. Run them on untrusted code
only in a container or virtual machine without secrets.

| Command                                                             | Runs from the repository                                              |
| ------------------------------------------------------------------- | --------------------------------------------------------------------- |
| `skytest`                                                           | Config, test files, `conftest.star`, preludes and the files they load |
| `skycheck`, `sky-ci`                                                | Config, if it is `config.sky` or `sky.star`                           |
| `skylint`                                                           | Config, plus project checks in builds that include the runner          |
| `skyrepl`                                                           | The files you give it and the files they load                         |
| `skyls` (language server), `skyfmt`, `skydoc`, `skyquery`, `skycov` | No code. Of the config formats they read only static ones             |

The `sky` command runs the same tools under its subcommands.

New release archives exclude the executable lint check runner. Default source
builds include it and run enabled project checks unless you pass
`--plugins=false`. Check `skylint --help` for your build. In either case,
`config.sky` and `sky.star` can still run.

### Config files

Sky searches for `config.sky`, `sky.star` or `sky.toml` from the current
directory up to the Git root. Outside a Git repository, it searches up to the
filesystem root. `SKY_CONFIG` names one instead.

- A Starlark config can read any environment variable with `getenv` and print
  it. Do not run these tools on untrusted code where secrets are in the
  environment, such as a CI job with credentials.
- A config can point `skytest` at files outside the repository, for preludes,
  stubs and repositories.
- A Starlark config is stopped after 5 seconds by default. Its memory use is not
  limited.

### Tests

The test code has no built-in for running programs or for network access. That
does not make it safe to run:

- Loads are limited to the repository and its mapped repositories inside a tree
  with a Bazel repository marker, such as `MODULE.bazel`. Relative loads from a
  file outside any such tree are not limited.
- Snapshot tests create and update files. They follow symbolic links, also out of the
  repository.
- With coverage on, `skytest` replaces the file that the config names as
  `test.coverage.output`, which can be outside the repository.
- The config can change or disable the test timeout. Memory is not limited.

### Network

Of Sky's commands, only `sky` links an HTTP client, for its plugin features. The
standalone analysis tools and `skyls` do not.

## Plugins

**Native plugins run with your permissions and your whole environment**,
including when `sky plugin inspect` asks one for its metadata. Install only
plugins you trust. `sky <name>` runs an installed plugin of that name.

WASI plugins get no files, clock or randomness unless `sky plugin run` is given
`--wasi-workspace`, `--wasi-config`, `--wasi-clock` or `--wasi-random`.

- Directory grants are read-only and are not supported on Windows. Grant only
  directories you trust. Do not grant system directories such as `/proc`.
- Memory is limited to 256 MiB. When a plugin runs, its time and output are not
  limited.
- A plugin reads your standard input and writes to your terminal. Review WASI
  plugins too.

Checksums:

| Install from  | SHA-256                                          |
| ------------- | ------------------------------------------------ |
| A marketplace | Required, taken from the marketplace's own index |
| `--url`       | Checked only if you pass `--sha256`              |
| `--path`      | Not checked                                      |

A marketplace checksum does not protect you from a marketplace that is
malicious or altered: it can change the file and the checksum together. Use
`https://` for marketplaces and downloads, since Sky also accepts `http://`.
Installed plugins are not checked again when they run.
