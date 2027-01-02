import type { LanguageServer } from "basevsc/server";
import * as vscode from "vscode";
import { ExtensionContext } from "./context";
import { registerDebugger } from "./debug/adapter";
import { registerTests } from "./debug/testing";
import { createServer } from "./server/client";

let running: { ctx: ExtensionContext; server: LanguageServer } | undefined;

export function activate(context: vscode.ExtensionContext): void {
  const outputChannel = vscode.window.createOutputChannel("Sky - Starlark", { log: true });
  outputChannel.info("Activating Sky - Starlark extension...");

  const ctx = new ExtensionContext(context, outputChannel);
  const server = createServer(ctx);
  running = { ctx, server };

  registerDebugger(ctx);
  registerTests(ctx);

  ctx.registerCommand("sky-starlark.restartServer", async () => {
    outputChannel.info("Restarting language server...");
    await server.restart();
  });

  // Not awaited: VS Code holds the restart command until activation finishes.
  void server.start();

  outputChannel.info("Sky - Starlark extension activated");
}

export async function deactivate(): Promise<void> {
  const current = running;
  running = undefined;
  if (current === undefined) {
    return;
  }
  try {
    await current.server.dispose();
  } finally {
    current.ctx.dispose();
  }
}
