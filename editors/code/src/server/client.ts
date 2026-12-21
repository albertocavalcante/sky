import * as vscode from "vscode";
import {
  LanguageClient,
  type LanguageClientOptions,
  type ServerOptions,
  State,
  TransportKind,
} from "vscode-languageclient/node";
import type { ExtensionContext } from "../context";
import { findExecutableOnPath } from "./pathLookup";

const SERVER_BINARY_NAME = "skyls";

export async function restartLanguageServer(ctx: ExtensionContext): Promise<void> {
  return ctx.schedule(async () => {
    try {
      await ctx.disposeClient();
    } catch (error) {
      ctx.outputChannel.error(`Language server could not be stopped: ${String(error)}`);
      ctx.setStatus("error", "Language server could not be stopped; see output for details");
      return;
    }
    try {
      await activateLanguageServer(ctx);
    } catch (error) {
      ctx.outputChannel.error(`Language server failed to start: ${String(error)}`);
      try {
        await ctx.disposeClient();
      } catch (disposeError) {
        ctx.outputChannel.error(`Language server cleanup failed: ${String(disposeError)}`);
      } finally {
        ctx.setStatus("error", "Language server failed to start; see output for details");
      }
    }
  });
}

async function activateLanguageServer(ctx: ExtensionContext): Promise<void> {
  ctx.setStatus("starting");

  const serverPath = findServerBinary(ctx);
  if (serverPath === undefined) {
    ctx.setStatus("error", "Language server binary not found");
    return;
  }

  const serverOptions: ServerOptions = {
    run: {
      command: serverPath,
      args: [],
      transport: TransportKind.stdio,
    },
    debug: {
      command: serverPath,
      args: ["-v"],
      transport: TransportKind.stdio,
    },
  };

  const clientOptions: LanguageClientOptions = {
    documentSelector: [
      { scheme: "file", language: "starlark" },
      { scheme: "untitled", language: "starlark" },
    ],
    synchronize: { fileEvents: ctx.fileWatcher },
    outputChannel: ctx.outputChannel,
    traceOutputChannel: ctx.outputChannel,
  };

  ctx.client = new LanguageClient(
    "sky-starlark",
    "Sky - Starlark Language Server",
    serverOptions,
    clientOptions
  );

  ctx.clientListener = ctx.client.onDidChangeState((event) => {
    switch (event.newState) {
      case State.Stopped:
        ctx.setStatus("stopped");
        break;
      case State.Starting:
        ctx.setStatus("starting");
        break;
      case State.Running:
        ctx.setStatus("ready");
        break;
    }
  });

  await ctx.client.start();
}

function findServerBinary(ctx: ExtensionContext): string | undefined {
  const config = vscode.workspace.getConfiguration("sky-starlark");
  const explicitPath = config.get<string>("server.path");

  // 1. Check explicit configuration
  if (explicitPath !== undefined && explicitPath !== "") {
    ctx.outputChannel.info(`Using configured server path: ${explicitPath}`);
    return explicitPath;
  }

  // 2. Check if server is in PATH
  const which = findExecutableOnPath(SERVER_BINARY_NAME);
  if (which !== undefined) {
    ctx.outputChannel.info(`Found ${SERVER_BINARY_NAME} in PATH: ${which}`);
    return which;
  }

  // 3. TODO: Check bundled binary in extension directory
  // const bundled = getBundledServerPath(ctx);
  // if (bundled !== undefined) return bundled;

  ctx.outputChannel.warn(
    `Language server '${SERVER_BINARY_NAME}' not found. ` +
      `Please install it or set 'sky-starlark.server.path' in settings.`
  );
  return undefined;
}
