import type { ServerSession } from "basevsc/server";
import type * as vscode from "vscode";

/** Read only the native definition documents exposed by the running server. */
function isActive(session: ServerSession, token: vscode.CancellationToken): boolean {
  return !token.isCancellationRequested && !session.signal.aborted;
}

export function nativeContentProvider(
  getSession: () => ServerSession | undefined
): vscode.TextDocumentContentProvider {
  return {
    async provideTextDocumentContent(uri, token): Promise<string> {
      if (
        uri.scheme !== "starlark" ||
        uri.authority !== "" ||
        uri.query !== "" ||
        uri.fragment !== "" ||
        !/^\/native\/[A-Za-z_][A-Za-z0-9_]*\.bzl$/u.test(uri.path)
      ) {
        throw new Error("Invalid Starlark native definition URI");
      }
      const session = getSession();
      const experimental: unknown = session?.initializeResult?.capabilities.experimental;
      if (
        session === undefined ||
        !isActive(session, token) ||
        typeof experimental !== "object" ||
        experimental === null ||
        !("starlarkFileContents" in experimental) ||
        experimental.starlarkFileContents !== true
      ) {
        throw new Error("Starlark native definitions are unavailable");
      }
      const result: unknown = await session.sendRequest(
        "starlark/fileContents",
        { uri: `starlark:${uri.path}` },
        token
      );
      if (
        !isActive(session, token) ||
        getSession() !== session ||
        typeof result !== "object" ||
        result === null ||
        !("contents" in result) ||
        typeof result.contents !== "string"
      ) {
        throw new Error("Starlark native definition is unavailable");
      }
      return result.contents;
    },
  };
}
