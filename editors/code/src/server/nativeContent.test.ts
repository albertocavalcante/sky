import { describe, expect, it, vi } from "vitest";
import type { ServerSession } from "basevsc/server";
import type * as vscode from "vscode";
import { nativeContentProvider } from "./nativeContent";

function uri(path: string, overrides: Record<string, string> = {}): vscode.Uri {
  return {
    scheme: "starlark",
    authority: "",
    path,
    query: "",
    fragment: "",
    ...overrides,
    toString: () => `starlark:${path}`,
  } as unknown as vscode.Uri;
}
const token = {
  isCancellationRequested: false,
  onCancellationRequested: vi.fn(),
} as unknown as vscode.CancellationToken;
function session(
  sendRequest = vi.fn().mockResolvedValue({ contents: "def len(): pass\n" })
): ServerSession {
  return {
    signal: new AbortController().signal,
    initializeResult: { capabilities: { experimental: { starlarkFileContents: true } } },
    sendRequest,
  } as unknown as ServerSession;
}

describe("native content", () => {
  it("requests only a supported native URI from the live session", async () => {
    const current = session();
    const provider = nativeContentProvider(() => current);
    expect(await provider.provideTextDocumentContent(uri("/native/len.bzl"), token)).toBe(
      "def len(): pass\n"
    );
    expect(current.sendRequest).toHaveBeenCalledWith(
      "starlark/fileContents",
      { uri: "starlark:/native/len.bzl" },
      token
    );
  });
  it.each([
    uri("/native/../x.bzl"),
    uri("/native/a-b.bzl"),
    uri("/native/é.bzl"),
    uri("/native/x.bzl", { authority: "host" }),
    uri("/native/x.bzl", { query: "q" }),
    uri("/native/x.bzl", { fragment: "f" }),
    uri("/other/x.bzl"),
    uri("/native/1x.bzl"),
  ])("rejects invalid URI %#", async (value) => {
    const current = session();
    await expect(
      nativeContentProvider(() => current).provideTextDocumentContent(value, token)
    ).rejects.toThrow();
    expect(current.sendRequest).not.toHaveBeenCalled();
  });
  it("handles missing or older servers and missing content", async () => {
    await expect(
      nativeContentProvider(() => undefined).provideTextDocumentContent(uri("/native/x.bzl"), token)
    ).rejects.toThrow();
    const old = session();
    Object.assign(old, { initializeResult: { capabilities: {} } });
    await expect(
      nativeContentProvider(() => old).provideTextDocumentContent(uri("/native/x.bzl"), token)
    ).rejects.toThrow();
    expect(old.sendRequest).not.toHaveBeenCalled();
    await expect(
      nativeContentProvider(() =>
        session(vi.fn().mockResolvedValue({ contents: null }))
      ).provideTextDocumentContent(uri("/native/x.bzl"), token)
    ).rejects.toThrow();
  });
  it("rejects malformed responses, request failures, and a stopped session", async () => {
    const malformed = session(vi.fn().mockResolvedValue({ contents: 123 }));
    await expect(
      nativeContentProvider(() => malformed).provideTextDocumentContent(uri("/native/x.bzl"), token)
    ).rejects.toThrow();
    const failed = session(vi.fn().mockRejectedValue(new Error("connection lost")));
    await expect(
      nativeContentProvider(() => failed).provideTextDocumentContent(uri("/native/x.bzl"), token)
    ).rejects.toThrow("connection lost");
    const controller = new AbortController();
    const stopped = session();
    Object.assign(stopped, { signal: controller.signal });
    controller.abort();
    await expect(
      nativeContentProvider(() => stopped).provideTextDocumentContent(uri("/native/x.bzl"), token)
    ).rejects.toThrow();
    expect(stopped.sendRequest).not.toHaveBeenCalled();
  });

  it("rejects cancellation and results from a replaced session", async () => {
    let resolve!: (value: unknown) => void;
    const first = session(
      vi.fn().mockImplementation(
        async () =>
          new Promise((r) => {
            resolve = r;
          })
      )
    );
    let current = first;
    const provider = nativeContentProvider(() => current);
    const pending = provider.provideTextDocumentContent(uri("/native/x.bzl"), token);
    current = session();
    resolve({ contents: "stale" });
    await expect(pending).rejects.toThrow();
    await expect(
      provider.provideTextDocumentContent(uri("/native/x.bzl"), {
        ...token,
        isCancellationRequested: true,
      })
    ).rejects.toThrow();
  });
});
