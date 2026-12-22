# Archive

Old plans, proposals and one-off reports. They are kept for background and are
not maintained. For how Sky works today, see the [documentation site](https://albertocavalcante.github.io/sky/).

| Document                                                                  | What happened                                                                                                        |
| ------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| [LSP semantic tokens plan](PLAN-semantic-tokens.md)                       | The plan shipped; `skyls` serves semantic tokens.                                                                    |
| [CI integration ideas](IDEAS-ci-integration.md)                           | Partly built; the rest is not planned work.                                                                          |
| [Dialect support RFC](RFC-dialect-support.md)                             | Not built as written; Sky uses dialect files and `[dialect]` in `sky.toml`.                                          |
| [Plugin-first architecture RFC](RFC-plugin-architecture.md)               | The plugin system and the two `sky` builds shipped.                                                                  |
| [Virtual modules RFC](RFC-virtual-modules.md)                             | Loads from external repositories are still unresolved.                                                               |
| [RFC-001: test framework](RFC-001-testing-framework.md)                   | Mostly built; `session` scope, `@mark` decorators, property testing, benchmarking and IDE test integration were not. |
| [RFC-001 open questions](RFC-001-open-questions-discussion.md)            | A design discussion; Starlark has no decorators, whatever the text below says.                                       |
| [Builtin feature requests](FEATURE_REQUESTS_BUILTINS.md)                  | Partly built; this is not a list of open work.                                                                       |
| [Testing feature requests](FEATURE_REQUESTS_TESTING.md)                   | Partly built; this is not a list of open work.                                                                       |
| [starlark-go-x extension specification](STARLARK_GO_X_SPEC.md)            | Outdated; its status table and coverage API do not match the fork.                                                   |
| [starlark-go-x benchmark results](benchmark-results.md)                   | One run from 2026-02-03; the raw data was not kept in the repository.                                                |
| [Coverage instrumentation research](coverage-instrumentation-research.md) | Background research for the coverage hook.                                                                           |
