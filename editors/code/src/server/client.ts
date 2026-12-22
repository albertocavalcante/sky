import { homedir } from "node:os";
import { createLanguageServer, type LanguageServer, type LaunchSpec } from "basevsc/server";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { findExecutableOnPath } from "./pathLookup";

const SERVER_BINARY_NAME = "skyls";

/** How long the server gets from finding it to its answer to `initialize`. */
const START_TIMEOUT_SECONDS = 30;

/** Runs `skyls` and shows its state. The caller starts and disposes it. */
export function createServer(
  ctx: ExtensionContext,
  startTimeoutSeconds: () => number = () => START_TIMEOUT_SECONDS
): LanguageServer {
  // A server that is not installed is a hint in the status bar, not an error popup.
  let notInstalled = false;

  const server = createLanguageServer({
    id: "sky-starlark",
    name: "Sky - Starlark Language Server",
    context: ctx.extensionContext,
    log: ctx.outputChannel,
    startTimeoutSeconds,
    launch: async (signal): Promise<LaunchSpec> => {
      notInstalled = false;
      const command = await findServerBinary(ctx, signal);
      signal.throwIfAborted();
      if (command === undefined) {
        notInstalled = true;
        throw new Error(
          `'${SERVER_BINARY_NAME}' was not found. ` +
            "Install it or set 'sky-starlark.server.path' in your user settings."
        );
      }
      const development = ctx.extensionContext.extensionMode === vscode.ExtensionMode.Development;
      return {
        command,
        args: development ? ["-v"] : [],
        // Not the workspace folder: opening one must not affect what the server loads.
        cwd: homedir(),
      };
    },
    client: () => ({
      documentSelector: [
        { scheme: "file", language: "starlark" },
        { scheme: "untitled", language: "starlark" },
      ],
      synchronize: { fileEvents: ctx.fileWatcher },
      traceOutputChannel: ctx.outputChannel,
    }),
  });

  server.onDidChangeState((state) => {
    switch (state.status) {
      case "starting":
        ctx.setStatus("starting");
        break;
      case "running":
        ctx.setStatus("ready");
        break;
      case "stopping":
        break; // Either stopped or starting again in a moment.
      case "stopped":
        ctx.setStatus("stopped");
        break;
      case "failed":
        if (notInstalled) {
          ctx.setStatus("error", "Language server binary not found");
        } else {
          ctx.setStatus("error", "Language server failed; see output for details");
          void vscode.window.showErrorMessage(`Sky - Starlark: ${state.message}`);
        }
        break;
    }
  });
  return server;
}

async function findServerBinary(
  ctx: ExtensionContext,
  signal: AbortSignal
): Promise<string | undefined> {
  const configured = vscode.workspace.getConfiguration("sky-starlark").get<string>("server.path");
  if (configured !== undefined && configured !== "") {
    ctx.outputChannel.info(`Using configured server path: ${configured}`);
    return configured;
  }
  const found = await findExecutableOnPath(SERVER_BINARY_NAME, signal);
  if (found !== undefined) {
    ctx.outputChannel.info(`Found ${SERVER_BINARY_NAME} in PATH: ${found}`);
  }
  return found;
}
