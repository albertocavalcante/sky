import * as vscode from "vscode";

type ServerStatus = "starting" | "ready" | "error" | "stopped";

/**
 * What the extension shows and watches, whichever server is running.
 */
export class ExtensionContext {
  readonly fileWatcher: vscode.FileSystemWatcher;
  readonly directoryDeleteWatcher: vscode.FileSystemWatcher;

  private readonly disposables: { dispose: () => unknown }[] = [];
  private readonly statusBarItem: vscode.StatusBarItem;

  constructor(
    readonly extensionContext: vscode.ExtensionContext,
    readonly outputChannel: vscode.LogOutputChannel
  ) {
    // Keep in sync with internal/starlark/filekind/filekind.go. The last
    // two names, *.sky and *.star include the lint configuration files.
    // .bazelignore is not Starlark, but it decides which loads are checked. Bazel
    // adds the names in prelude_bazel to BUILD files.
    this.fileWatcher = vscode.workspace.createFileSystemWatcher(
      "**/{*.bzl,*.scl,*.bxl,*.star,*.starlark,*.sky,*.skyi,*.axl,*.ipd,*.plz,*.pconf,*.pinc,*.mpconf,*.BUILD,*.BUILD.bazel,*_BUILD.bazel,BUILD,BUILD.bazel,BUILD.oss,BUILD.*.bazel,BUILD.*.oss,WORKSPACE,WORKSPACE.bazel,WORKSPACE.oss,WORKSPACE.bzlmod,WORKSPACE.*.bazel,WORKSPACE.*.oss,*MODULE.bazel,.bazelignore,REPO.bazel,VENDOR.bazel,prelude_bazel,BUCK,.buckconfig,.buckroot,.buckconfig.local,.buckconfig.d,Tiltfile,.skylint.json,sky.toml}",
      false,
      false,
      true
    );
    // The broad watcher handles all deletes exactly once.
    // VS Code reports a deleted directory by its own URI rather than each
    // Starlark file inside it. Ignore create/change events so unrelated files
    // do not wake the language server.
    this.directoryDeleteWatcher = vscode.workspace.createFileSystemWatcher(
      "**/*",
      true,
      true,
      false
    );
    this.disposables.push(this.fileWatcher, this.directoryDeleteWatcher, this.outputChannel);
    this.statusBarItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 100);
    this.statusBarItem.name = "Sky - Starlark";
    this.disposables.push(this.statusBarItem);
  }

  registerDisposable(disposable: vscode.Disposable): void {
    this.disposables.push(disposable);
  }

  registerCommand(command: string, callback: (...args: unknown[]) => Promise<void> | void): void {
    const disposable = vscode.commands.registerCommand(command, callback);
    this.extensionContext.subscriptions.push(disposable);
  }

  setStatus(status: ServerStatus, detail?: string): void {
    const name = "Sky - Starlark";
    switch (status) {
      case "starting":
        this.statusBarItem.text = `$(sync~spin) ${name}`;
        this.statusBarItem.tooltip = `${name}: Starting...`;
        break;
      case "ready":
        this.statusBarItem.text = `$(check) ${name}`;
        this.statusBarItem.tooltip = detail !== undefined ? `${name}: ${detail}` : `${name}: Ready`;
        break;
      case "error":
        this.statusBarItem.text = `$(error) ${name}`;
        this.statusBarItem.tooltip = detail !== undefined ? `${name}: ${detail}` : `${name}: Error`;
        break;
      case "stopped":
        this.statusBarItem.text = `$(circle-slash) ${name}`;
        this.statusBarItem.tooltip = `${name}: Stopped`;
        break;
    }
    this.statusBarItem.show();
  }

  dispose(): void {
    const disposables = this.disposables.splice(0);
    for (const d of disposables) {
      try {
        d.dispose();
      } catch {
        // Continue cleaning up remaining resources if one disposable fails.
      }
    }
  }
}
