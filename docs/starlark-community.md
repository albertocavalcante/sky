# Starlark in the community

These projects show how developers use Starlark in their own tools.
Inclusion here doesn’t imply that Sky uses or integrates with a project.
See [what Sky uses](../README.md#what-sky-uses) for direct credits.

- **Embed Starlark in Rust.** Meta’s [starlark-rust](https://github.com/meta/starlark-rust)
  powers Buck2 and lets Rust applications expose their own types and functions to Starlark.
- **Add a project command.** [Aspect CLI](https://github.com/aspect-build/aspect-cli)
  lets you define commands in AXL, its Starlark dialect. See how to
  [turn code generation into `aspect codegen`](https://albertocavalcante.github.io/sky/starlark/aspect-cli-axl/#add-a-command).
- **Edit BUILD files in bulk.** [Buildozer](https://github.com/bazel-contrib/buildtools/tree/main/buildozer)
  can add a dependency to many Bazel targets in one command.
- **Teach an editor about a host.** [Tilt’s starlark-lsp](https://github.com/tilt-dev/starlark-lsp)
  powers the Tiltfile extension for VS Code and lets hosts supply their own built-ins.
- **Follow a build in an IDE.** [JetBrains’ Hirschgarten](https://github.com/JetBrains/hirschgarten)
  brings Starlark highlighting, navigation and debugging to IntelliJ IDEA through its Bazel plugin.
  [Stack Build’s Bazel extension](https://github.com/stackb/bazel-stack-vscode)
  lets VS Code users follow Bazel labels and debug Starlark during a build.
- **Debug in a browser.** Laurent Le Brun’s [stardbg](https://github.com/laurentlb/stardbg)
  is an experimental web debugger for Starlark running in Bazel.
