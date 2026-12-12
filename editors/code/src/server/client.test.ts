import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import { ExtensionContext } from "../context";
import { activateLanguageServer } from "./client";

const mocks = vi.hoisted(() => {
  const watcher = { dispose: vi.fn() };
  const status = { show: vi.fn(), dispose: vi.fn() };
  const clients: { stop: ReturnType<typeof vi.fn> }[] = [];
  const options: { synchronize: { fileEvents: unknown } }[] = [];
  return { watcher, status, clients, options, createWatcher: vi.fn(() => watcher) };
});

vi.mock("vscode", () => ({
  workspace: {
    createFileSystemWatcher: mocks.createWatcher,
    getConfiguration: (): { get: () => string } => ({ get: (): string => "/path/to/skyls" }),
  },
  window: { createStatusBarItem: (): typeof mocks.status => mocks.status },
  ["StatusBarAlignment"]: { ["Left"]: 1 },
}));

vi.mock("vscode-languageclient/node", () => ({
  ["LanguageClient"]: class {
    stop = vi.fn().mockResolvedValue(undefined);
    start = vi.fn().mockResolvedValue(undefined);
    onDidChangeState = vi.fn();
    constructor(
      _id: string,
      _name: string,
      _server: unknown,
      options: (typeof mocks.options)[number]
    ) {
      mocks.options.push(options);
      mocks.clients.push(this);
    }
  },
  ["State"]: { ["Stopped"]: 1, ["Starting"]: 2, ["Running"]: 3 },
  ["TransportKind"]: { stdio: 0 },
}));

describe("language server watcher", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.clients.length = 0;
    mocks.options.length = 0;
  });

  it("reuses the watcher across client restarts and disposes it", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    await activateLanguageServer(ctx);
    await ctx.client?.stop();
    await activateLanguageServer(ctx);
    expect(mocks.createWatcher).toHaveBeenCalledOnce();
    expect(mocks.createWatcher).toHaveBeenCalledWith(
      "**/{*.bzl,*.bxl,*.star,*.starlark,*.sky,*.skyi,*.axl,*.ipd,*.plz,*.pconf,*.pinc,*.mpconf,BUILD,BUILD.bazel,WORKSPACE,WORKSPACE.bazel,MODULE.bazel,BUCK,Tiltfile}"
    );
    expect(mocks.options.map((option) => option.synchronize.fileEvents)).toEqual([
      mocks.watcher,
      mocks.watcher,
    ]);
    expect(mocks.watcher.dispose).not.toHaveBeenCalled();
    await ctx.dispose();
    expect(mocks.watcher.dispose).toHaveBeenCalledOnce();
  });

  it("disposes the watcher if stopping the client fails", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    await activateLanguageServer(ctx);
    mocks.clients[0]?.stop.mockRejectedValueOnce(new Error("stop failed"));
    await expect(ctx.dispose()).rejects.toThrow("stop failed");
    expect(mocks.watcher.dispose).toHaveBeenCalledOnce();
  });
});
