import * as vscode from "vscode";
import type { LanguageClient } from "vscode-languageclient/node";

type ServerStatus = "starting" | "ready" | "error" | "stopped";

/**
 * Central extension context managing all state and providing clean disposal.
 * Pattern derived from rust-analyzer.
 */
export class ExtensionContext {
  client: LanguageClient | undefined;
  clientListener: vscode.Disposable | undefined;
  serverVersion: string | undefined;
  readonly fileWatcher: vscode.FileSystemWatcher;

  private readonly disposables: vscode.Disposable[] = [];
  private readonly statusBarItem: vscode.StatusBarItem;
  private pending: Promise<void> = Promise.resolve();
  private startRequest = new AbortController();
  private disposed = false;
  private disposal: Promise<void> | undefined;

  constructor(
    readonly extensionContext: vscode.ExtensionContext,
    readonly outputChannel: vscode.LogOutputChannel
  ) {
    // Keep in sync with internal/starlark/query/index/discovery.go. The last
    // two names, *.sky and *.star include the lint configuration files.
    this.fileWatcher = vscode.workspace.createFileSystemWatcher(
      "**/{*.bzl,*.scl,*.bxl,*.star,*.starlark,*.sky,*.skyi,*.axl,*.ipd,*.plz,*.pconf,*.pinc,*.mpconf,*.BUILD,*.BUILD.bazel,BUILD,BUILD.bazel,BUILD.oss,BUILD.*.bazel,BUILD.*.oss,WORKSPACE,WORKSPACE.bazel,WORKSPACE.oss,WORKSPACE.bzlmod,WORKSPACE.*.bazel,WORKSPACE.*.oss,*MODULE.bazel,REPO.bazel,VENDOR.bazel,BUCK,.buckconfig,Tiltfile,.skylint.json,sky.toml}"
    );
    this.disposables.push(this.fileWatcher, this.outputChannel);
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

  /** Cancel the start in flight and any queued ones; the signal belongs to the new request. */
  supersedeStarts(): AbortSignal {
    this.startRequest.abort();
    this.startRequest = new AbortController();
    return this.startRequest.signal;
  }

  async schedule(task: () => Promise<void>): Promise<void> {
    if (this.disposed) {
      return;
    }
    const run = this.pending.then(async () => {
      if (!this.disposed) {
        await task();
      }
    });
    this.pending = run.then(
      () => undefined,
      () => undefined
    );
    return run;
  }

  async disposeClient(): Promise<void> {
    const client = this.client;
    this.clientListener?.dispose();
    this.clientListener = undefined;
    await client?.dispose();
    this.client = undefined;
  }

  async dispose(): Promise<void> {
    if (this.disposal !== undefined) {
      return this.disposal;
    }
    this.disposed = true;
    this.startRequest.abort();
    this.disposal = this.pending.then(async () => {
      try {
        await this.disposeClient();
      } finally {
        for (const d of this.disposables) {
          d.dispose();
        }
      }
    });
    return this.disposal;
  }
}
