import { homedir } from "node:os";
import { createLanguageServer, type LanguageServer } from "basevsc/server";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { nativeContentProvider } from "./nativeContent";

const SERVER_BINARY_NAME = "skyls";

/** How long the server gets to answer `initialize`. */
const START_TIMEOUT_SECONDS = 30;

const NOT_INSTALLED =
  `'${SERVER_BINARY_NAME}' was not found on PATH. ` +
  "Install it or set 'sky-starlark.server.path' in your user settings.";

/** Runs `skyls` and shows its state. The caller starts and disposes it. */
export function createServer(
  ctx: ExtensionContext,
  startTimeoutSeconds: () => number = () => START_TIMEOUT_SECONDS
): LanguageServer {
  const server = createLanguageServer({
    id: "sky-starlark",
    name: "Sky - Starlark Language Server",
    context: ctx.extensionContext,
    log: ctx.outputChannel,
    startTimeoutSeconds,
    launch: () => {
      const command = configuredPath() || SERVER_BINARY_NAME;
      ctx.outputChannel.info(`Server command: ${command}`);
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
      initializationOptions: { starlarkFileContents: true },
      synchronize: { fileEvents: [ctx.fileWatcher, ctx.directoryDeleteWatcher] },
      traceOutputChannel: ctx.outputChannel,
    }),
  });

  ctx.registerDisposable(
    vscode.workspace.registerTextDocumentContentProvider(
      "starlark",
      nativeContentProvider(() => server.session)
    )
  );

  // skyls takes its workspace roots at initialize. The server lifecycle
  // replaces an in-flight start and ignores restart requests after disposal.
  ctx.registerDisposable(
    vscode.workspace.onDidChangeWorkspaceFolders(() => {
      if (vscode.workspace.isTrusted) {
        void server.restart();
      }
    })
  );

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
        if (state.reason === "not-found" && configuredPath() === "") {
          // Not installed: a hint, not an error popup.
          ctx.setStatus("error", NOT_INSTALLED);
          ctx.outputChannel.warn(NOT_INSTALLED);
        } else {
          ctx.setStatus("error", "Language server failed; see output for details");
          void vscode.window.showErrorMessage(`Sky - Starlark: ${state.message}`);
        }
        break;
    }
  });
  return server;
}

/** Empty when the user has not chosen a binary; `skyls` is then looked up on PATH. */
function configuredPath(): string {
  return (
    vscode.workspace.getConfiguration("sky-starlark").get<string>("server.path") ?? ""
  ).trim();
}
