import * as vscode from "vscode";
import type { LanguageClient } from "vscode-languageclient/node";

type ServerStatus = "starting" | "ready" | "error" | "stopped";

/**
 * Central extension context managing all state and providing clean disposal.
 * Pattern derived from rust-analyzer.
 */
export class ExtensionContext {
  client: LanguageClient | undefined;
  serverVersion: string | undefined;
  readonly fileWatcher: vscode.FileSystemWatcher;

  private readonly disposables: vscode.Disposable[] = [];
  private readonly statusBarItem: vscode.StatusBarItem;

  constructor(
    readonly extensionContext: vscode.ExtensionContext,
    readonly outputChannel: vscode.LogOutputChannel
  ) {
    // Keep in sync with internal/starlark/query/index/discovery.go.
    this.fileWatcher = vscode.workspace.createFileSystemWatcher(
      "**/{*.bzl,*.bxl,*.star,*.starlark,*.sky,*.skyi,*.axl,*.ipd,*.plz,*.pconf,*.pinc,*.mpconf,BUILD,BUILD.bazel,WORKSPACE,WORKSPACE.bazel,MODULE.bazel,BUCK,Tiltfile}"
    );
    this.disposables.push(this.fileWatcher);
    this.statusBarItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 100);
    this.statusBarItem.name = "Sky - Starlark";
    this.disposables.push(this.statusBarItem);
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

  async dispose(): Promise<void> {
    try {
      if (this.client !== undefined) {
        await this.client.stop();
      }
    } finally {
      for (const d of this.disposables) {
        d.dispose();
      }
    }
  }
}
