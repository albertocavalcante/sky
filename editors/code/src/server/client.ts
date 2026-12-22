import * as vscode from "vscode";
import {
  CloseAction,
  type CloseHandlerResult,
  type ErrorHandler,
  type ErrorHandlerResult,
  LanguageClient,
  type LanguageClientOptions,
  State,
} from "vscode-languageclient/node";
import type { ExtensionContext } from "../context";
import { findExecutableOnPath } from "./pathLookup";
import { ServerProcess } from "./serverProcess";

const SERVER_BINARY_NAME = "skyls";

/** How long the server gets to answer `initialize`. */
const START_TIMEOUT_MS = 30_000;

class ServerClient extends LanguageClient {
  private stopping = false;

  constructor(
    private readonly server: ServerProcess,
    clientOptions: LanguageClientOptions
  ) {
    super(
      "sky-starlark",
      "Sky - Starlark Language Server",
      async () => server.spawn(),
      clientOptions
    );
  }

  /** The base class rejects unless the client is running, and leaves the process alive. */
  override async stop(timeout?: number): Promise<void> {
    this.stopping = true;
    try {
      if (this.state === State.Running) {
        await super.stop(timeout);
        await this.server.waitForExit();
      }
    } catch (error) {
      // Not fatal: killing the process stops it anyway.
      super.error("Language server did not shut down cleanly", error, false);
    } finally {
      await this.server.kill();
    }
  }

  /** No popups about a server the extension stopped itself; it reports that once. */
  override error(message: string, data?: unknown, showNotification?: boolean | "force"): void {
    super.error(message, data, this.stopping || this.server.killed ? false : showNotification);
  }
}

/**
 * (Re)start the server. Supersedes earlier requests: a start in flight is
 * cancelled and a queued one is skipped, so neither delays this one.
 */
export async function restartLanguageServer(
  ctx: ExtensionContext,
  timeoutMs: number = START_TIMEOUT_MS
): Promise<void> {
  const signal = ctx.supersedeStarts();
  const superseded = (): boolean => signal.aborted;
  return ctx.schedule(async () => {
    if (superseded()) {
      return;
    }
    try {
      await ctx.disposeClient();
    } catch (error) {
      ctx.outputChannel.error(`Language server could not be stopped: ${String(error)}`);
      ctx.setStatus("error", "Language server could not be stopped; see output for details");
      return;
    }
    try {
      await activateLanguageServer(ctx, signal, timeoutMs);
    } catch (error) {
      try {
        await ctx.disposeClient();
      } catch (disposeError) {
        ctx.outputChannel.error(`Language server cleanup failed: ${String(disposeError)}`);
      }
      if (superseded()) {
        ctx.outputChannel.info("Language server start cancelled");
      } else {
        reportStartFailure(ctx, error);
      }
    }
  });
}

function reportStartFailure(ctx: ExtensionContext, error: unknown): void {
  const reason = error instanceof Error ? error.message : String(error);
  ctx.outputChannel.error(`Language server failed to start: ${reason}`);
  ctx.setStatus("error", "Language server failed to start; see output for details");
  void vscode.window.showErrorMessage(`Sky - Starlark: language server failed to start: ${reason}`);
}

function timeoutError(timeoutMs: number): Error {
  return new Error(
    `${SERVER_BINARY_NAME} did not answer within ${String(timeoutMs / 1000)} seconds and was stopped`
  );
}

async function activateLanguageServer(
  ctx: ExtensionContext,
  signal: AbortSignal,
  timeoutMs: number
): Promise<void> {
  ctx.setStatus("starting");

  const serverPath = await findServerBinary(ctx, signal);
  signal.throwIfAborted();
  if (serverPath === undefined) {
    ctx.setStatus("error", "Language server binary not found");
    return;
  }

  const development = ctx.extensionContext.extensionMode === vscode.ExtensionMode.Development;
  // skyls always speaks LSP over stdio and rejects a `--stdio` flag.
  const server = new ServerProcess(serverPath, development ? ["-v"] : [], (message) => {
    ctx.outputChannel.error(message);
  });
  let connectionLost = false;
  const lostConnection = (): boolean => connectionLost;

  let defaultErrorHandler: ErrorHandler | undefined;
  const fallback = (): ErrorHandler => (defaultErrorHandler ??= client.createDefaultErrorHandler());

  const clientOptions: LanguageClientOptions = {
    documentSelector: [
      { scheme: "file", language: "starlark" },
      { scheme: "untitled", language: "starlark" },
    ],
    synchronize: { fileEvents: ctx.fileWatcher },
    outputChannel: ctx.outputChannel,
    traceOutputChannel: ctx.outputChannel,
    errorHandler: {
      error: (error, message, count): ErrorHandlerResult | Promise<ErrorHandlerResult> =>
        fallback().error(error, message, count),
      // Only a server that was working is restarted; one that exits during a
      // start has failed to start. The library clears its start promise once
      // this returns, so let that promise reject to its caller first.
      closed: async (): Promise<CloseHandlerResult> => {
        if (client.state === State.Running) {
          return fallback().closed();
        }
        connectionLost = true;
        await new Promise((resolve) => setImmediate(resolve));
        return { action: CloseAction.DoNotRestart, handled: true };
      },
    },
    // Replaces the library's own popup and retry prompt. It calls stop() next.
    initializationFailedHandler: (): boolean => false,
  };

  const client = new ServerClient(server, clientOptions);
  ctx.client = client;

  // The library restarts a crashed server by itself, so those starts need
  // their own deadline.
  let wasRunning = false;
  let crashRestartTimer: NodeJS.Timeout | undefined;
  const failCrashRestart = (error: Error): void => {
    ctx.clientListener?.dispose();
    client.stop().catch((stopError: unknown) => {
      ctx.outputChannel.error(`Language server cleanup failed: ${String(stopError)}`);
    });
    reportStartFailure(ctx, error);
  };
  const listener = client.onDidChangeState((event) => {
    clearTimeout(crashRestartTimer);
    switch (event.newState) {
      case State.Stopped:
        if (wasRunning && event.oldState === State.Starting) {
          failCrashRestart(
            new Error(
              `${SERVER_BINARY_NAME} could not be restarted after a crash; see output for details`
            )
          );
        } else {
          ctx.setStatus("stopped");
        }
        break;
      case State.Starting:
        ctx.setStatus("starting");
        if (wasRunning) {
          crashRestartTimer = setTimeout(() => {
            failCrashRestart(timeoutError(timeoutMs));
          }, timeoutMs);
        }
        break;
      case State.Running:
        wasRunning = true;
        ctx.setStatus("ready");
        break;
    }
  });
  ctx.clientListener = {
    dispose: (): void => {
      clearTimeout(crashRestartTimer);
      listener.dispose();
    },
  };

  try {
    await startWithDeadline(client, signal, timeoutMs);
  } catch (error) {
    if (!lostConnection() || signal.aborted) {
      throw error;
    }
    // The library only says that a pending response was rejected.
    await server.waitForExit();
    throw new Error(
      `${SERVER_BINARY_NAME} stopped before it was ready (${server.exit ?? "connection closed"})`
    );
  }
}

/** `start()` has no time limit of its own. The caller stops the client if this rejects. */
async function startWithDeadline(
  client: LanguageClient,
  signal: AbortSignal,
  timeoutMs: number
): Promise<void> {
  let timer: NodeJS.Timeout | undefined;
  const gaveUp = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => {
      reject(timeoutError(timeoutMs));
    }, timeoutMs);
    signal.addEventListener(
      "abort",
      () => {
        reject(new Error("Language server start was cancelled"));
      },
      { once: true }
    );
  });
  try {
    await Promise.race([client.start(), gaveUp]);
  } finally {
    clearTimeout(timer);
  }
  // start() can also resolve when the server exits before it is ready.
  if (client.state !== State.Running) {
    throw new Error(`${SERVER_BINARY_NAME} stopped before it was ready`);
  }
}

async function findServerBinary(
  ctx: ExtensionContext,
  signal: AbortSignal
): Promise<string | undefined> {
  const config = vscode.workspace.getConfiguration("sky-starlark");
  const explicitPath = config.get<string>("server.path");

  // 1. Check explicit configuration
  if (explicitPath !== undefined && explicitPath !== "") {
    ctx.outputChannel.info(`Using configured server path: ${explicitPath}`);
    return explicitPath;
  }

  // 2. Check if server is in PATH
  const which = await findExecutableOnPath(SERVER_BINARY_NAME, signal);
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
