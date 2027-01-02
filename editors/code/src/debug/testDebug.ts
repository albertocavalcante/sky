import { randomUUID } from "node:crypto";
import { basename, dirname } from "node:path";
import * as vscode from "vscode";
import { DEBUG_TYPE } from "./logic";

const SESSION_WAIT_MS = 10_000;
const activeLaunches = new Set<string>();

/** Check the workspace at adapter creation, after launch settings are resolved. */
export function checkFixtureTrust(useTestFixtures: boolean | undefined): void {
  if (useTestFixtures === true && !vscode.workspace.isTrusted) {
    throw new Error("Trust this workspace before debugging with test fixtures.");
  }
}

/** Reject a delayed adapter request even after the run's listeners are gone. */
export function isExpiredTestLaunch(config: vscode.DebugConfiguration): boolean {
  const token: unknown = config["skyTestRunToken"];
  return typeof token === "string" && !activeLaunches.has(token);
}

function usesTestConfig(folder: vscode.WorkspaceFolder | undefined): boolean {
  return folder?.uri.scheme === "file" && vscode.env.remoteName === undefined;
}

/** Without the project config, skydap accepts only names with the default prefix. */
export function canDebugTest(uri: vscode.Uri, name: string): boolean {
  return name.startsWith("test_") || usesTestConfig(vscode.workspace.getWorkspaceFolder(uri));
}

/** Use the same test helpers from the gutter and CodeLens. */
export function testLaunchConfiguration(
  folder: vscode.WorkspaceFolder | undefined,
  targetUri: vscode.Uri,
  testName: string | undefined
): vscode.DebugConfiguration {
  return {
    type: DEBUG_TYPE,
    name:
      testName !== undefined
        ? `Debug ${testName} (${basename(targetUri.fsPath)})`
        : `Debug ${basename(targetUri.fsPath)}`,
    request: "launch",
    mode: "test",
    program: targetUri.fsPath,
    testName,
    cwd: folder?.uri.fsPath,
    ...(usesTestConfig(folder) ? { useTestConfig: true } : {}),
  };
}

/** Start a native test debug session and return its DAP exit code. */
export async function debugTest(
  uri: vscode.Uri,
  name: string,
  signal: AbortSignal,
  run: vscode.TestRun
): Promise<number> {
  if (signal.aborted) {
    throw new Error("Test debugging cancelled");
  }

  if (!vscode.workspace.isTrusted) {
    throw new Error("Trust this workspace before debugging Starlark tests.");
  }
  const token = randomUUID();
  const folder = vscode.workspace.getWorkspaceFolder(uri);
  return new Promise<number>((resolve, reject) => {
    let session: vscode.DebugSession | undefined;
    let exitCode: number | undefined;
    let settled = false;
    let awaitingSession: ReturnType<typeof setTimeout> | undefined;
    let cancelled = false;
    let stopped = false;
    const disposables: vscode.Disposable[] = [];
    const matches = (candidate: vscode.DebugSession): boolean =>
      candidate.type === DEBUG_TYPE && candidate.configuration["skyTestRunToken"] === token;
    const cleanup = (): void => {
      activeLaunches.delete(token);
      clearTimeout(awaitingSession);
      signal.removeEventListener("abort", abort);
      for (const disposable of disposables.splice(0)) {
        disposable.dispose();
      }
    };
    const stop = (): void => {
      if (session !== undefined && !stopped) {
        stopped = true;
        void Promise.resolve(vscode.debug.stopDebugging(session)).catch((): void => {
          // The session may have already ended.
        });
      }
    };
    const fail = (error: Error): void => {
      if (settled) {
        return;
      }
      settled = true;
      cleanup();
      reject(error);
    };
    const abort = (): void => {
      if (settled) {
        return;
      }
      settled = true;
      cancelled = true;
      activeLaunches.delete(token);
      signal.removeEventListener("abort", abort);
      stop();
      reject(new Error("Test debugging cancelled"));
      // Allow a delayed launch to be stopped, even if startDebugging has
      // not resolved. A stalled launch must not retain listeners forever.
      if (session !== undefined) {
        cleanup();
      } else {
        clearTimeout(awaitingSession);
        awaitingSession = setTimeout(cleanup, SESSION_WAIT_MS);
      }
    };
    const attach = (candidate: vscode.DebugSession): void => {
      if (!matches(candidate)) {
        return;
      }
      clearTimeout(awaitingSession);
      session = candidate;
      if (cancelled) {
        stop();
        cleanup();
      }
    };
    const finish = (): void => {
      if (settled) {
        return;
      }
      if (exitCode === undefined) {
        fail(new Error("Debug session terminated without an exit code"));
        return;
      }
      settled = true;
      cleanup();
      resolve(exitCode);
    };
    disposables.push(
      vscode.debug.onDidStartDebugSession(attach),
      vscode.debug.onDidTerminateDebugSession((candidate) => {
        if (matches(candidate)) {
          finish();
        }
      }),
      vscode.debug.registerDebugAdapterTrackerFactory(DEBUG_TYPE, {
        createDebugAdapterTracker(candidate) {
          if (!matches(candidate)) {
            return undefined;
          }
          attach(candidate);
          return {
            onWillReceiveMessage(message: unknown): void {
              if (settled || typeof message !== "object" || message === null) {
                return;
              }
              const request = message as Record<string, unknown>;
              if (
                request["type"] === "request" &&
                (request["command"] === "terminate" || request["command"] === "disconnect")
              ) {
                fail(new Error("Debug session stopped before the test completed"));
              }
            },
            onDidSendMessage(message: unknown): void {
              if (settled || typeof message !== "object" || message === null) {
                return;
              }
              const m = message as Record<string, unknown>;
              if (m["type"] === "response" && m["command"] === "launch" && m["success"] === false) {
                stop();
                fail(new Error("Debug adapter rejected the test launch"));
              } else if (m["type"] === "event" && m["event"] === "terminated") {
                finish();
              } else if (m["type"] === "event" && m["event"] === "exited") {
                const body = m["body"];
                if (typeof body === "object" && body !== null) {
                  const code = (body as Record<string, unknown>)["exitCode"];
                  if (typeof code === "number" && Number.isInteger(code)) {
                    exitCode = code;
                  }
                }
              }
            },
            onError(error: Error): void {
              stop();
              fail(new Error(`Debug adapter error: ${error.message}`));
            },
            onExit(): void {
              if (!settled) {
                fail(new Error("Debug adapter exited before the session completed"));
              }
            },
          };
        },
      })
    );
    signal.addEventListener("abort", abort, { once: true });
    if (signal.aborted) {
      abort();
      cleanup();
      return;
    }
    activeLaunches.add(token);
    try {
      void Promise.resolve(
        vscode.debug.startDebugging(
          folder,
          {
            ...testLaunchConfiguration(folder, uri, name),
            cwd: folder?.uri.fsPath ?? dirname(uri.fsPath),
            skyTestRunToken: token,
          },
          { testRun: run, suppressSaveBeforeStart: true }
        )
      ).then(
        (started) => {
          if (!started) {
            if (cancelled) {
              cleanup();
            } else {
              fail(new Error("Could not start the test debug session"));
            }
          } else if (session === undefined && !settled) {
            // Only bound the gap between a successful launch and its events.
            // A session paused at a breakpoint can remain open indefinitely.
            awaitingSession = setTimeout(() => {
              fail(new Error("VS Code did not report a matching test debug session."));
            }, SESSION_WAIT_MS);
          }
        },
        (error: unknown) => {
          if (cancelled) {
            cleanup();
          } else {
            fail(error instanceof Error ? error : new Error(String(error)));
          }
        }
      );
    } catch (error: unknown) {
      fail(error instanceof Error ? error : new Error(String(error)));
    }
  });
}
