# The names of a PACKAGE.star file of lucicfg, for Sky. It cannot load anything.
#
# From lucicfg 1.47.0, luci-go commit 257a393fd33273741cd4dc182ebf0ab4635ffaea (2026-12-30):
#   names, signatures  lucicfg/starlark/pkg/builtins.star
# The descriptions are our own. List this file before lucicfg.pyi in sky.toml, because
# the first dialect whose pattern matches a file gets it.

dialect(
    format = 1,
    name = "lucicfg-package",
    extends = "starlark",
    files = ["PACKAGE.star"],
    implementation = "go",
    syntax = ["set"],
    format_style = "lucicfg",
)

pkg: Pkg

class Pkg:
    """Describe a package."""

    def declare(*, name: str, lucicfg: str):
        """Name the package and the oldest lucicfg that it needs. This comes first."""

    def depend(*, name: str, source):
        """Add another package, from pkg.source."""

    def resources(patterns: list[str]):
        """Choose the files that are not Starlark, for io.read_file."""

    def entrypoint(path: str):
        """Name a file that lucicfg can run."""

    source: PkgSource
    options: PkgOptions

class PkgSource:
    """Say where another package is."""

    def googlesource(*, host: str, repo: str, ref: str, path: str, revision: str):
        """Use a directory of a repository on googlesource.com."""

    def local(path: str):
        """Use another directory of this repository."""

class PkgOptions:
    """Options for the tools of lucicfg."""

    def lint_checks(checks: list[str]):
        """Choose the checks of lucicfg lint."""

    def fmt_rules(*, paths: list[str], function_args_sort: list[str] | None = None):
        """Choose how lucicfg fmt sorts keyword arguments. Sky does not read it."""
