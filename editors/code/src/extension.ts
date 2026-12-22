import * as vscode from "vscode";
import { ExtensionContext } from "./context";
import { restartLanguageServer } from "./server/client";

let ctx: ExtensionContext | undefined;

export function activate(context: vscode.ExtensionContext): void {
  const outputChannel = vscode.window.createOutputChannel("Sky - Starlark", { log: true });
  outputChannel.info("Activating Sky - Starlark extension...");

  const extCtx = new ExtensionContext(context, outputChannel);
  ctx = extCtx;

  extCtx.registerCommand("sky-starlark.restartServer", async () => {
    outputChannel.info("Restarting language server...");
    await restartLanguageServer(extCtx);
  });

  // Not awaited: VS Code holds the restart command until activation finishes.
  void restartLanguageServer(extCtx);

  outputChannel.info("Sky - Starlark extension activated");
}

export function deactivate(): Promise<void> | undefined {
  return ctx?.dispose();
}
