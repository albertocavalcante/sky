import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import { ExtensionContext } from "../context";
import { restartLanguageServer } from "./client";

const mocks = vi.hoisted(() => {
  const watcher = { dispose: vi.fn() };
  const status = { text: "", show: vi.fn(), dispose: vi.fn() };
  const clients: { stop: ReturnType<typeof vi.fn>; dispose: ReturnType<typeof vi.fn> }[] = [];
  const options: { synchronize: { fileEvents: unknown } }[] = [];
  const listener = { dispose: vi.fn() };
  const start = vi.fn().mockResolvedValue(undefined);
  const construct = vi.fn();
  const config = { path: "/path/to/skyls" };
  return {
    watcher,
    status,
    showErrorMessage: vi.fn().mockResolvedValue(undefined),
    clients,
    options,
    listener,
    start,
    construct,
    config,
    createWatcher: vi.fn(() => watcher),
  };
});

vi.mock("vscode", () => ({
  workspace: {
    createFileSystemWatcher: mocks.createWatcher,
    getConfiguration: (): { get: () => string } => ({ get: (): string => mocks.config.path }),
  },
  window: {
    createStatusBarItem: (): typeof mocks.status => mocks.status,
    showErrorMessage: mocks.showErrorMessage,
  },
  ["ExtensionMode"]: { ["Development"]: 2 },
  ["StatusBarAlignment"]: { ["Left"]: 1 },
}));

vi.mock("./pathLookup", () => ({ findExecutableOnPath: (): undefined => undefined }));

vi.mock("vscode-languageclient/node", () => ({
  ["LanguageClient"]: class {
    stop = vi.fn().mockResolvedValue(undefined);
    dispose = vi.fn().mockResolvedValue(undefined);
    start = mocks.start;
    state = 3;
    onDidChangeState = vi.fn(() => mocks.listener);
    constructor(
      _id: string,
      _name: string,
      _server: unknown,
      options: (typeof mocks.options)[number]
    ) {
      mocks.options.push(options);
      mocks.construct();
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
    mocks.config.path = "/path/to/skyls";
  });

  it("reuses the watcher across client restarts and disposes it", async () => {
    const output = { info: vi.fn(), dispose: vi.fn() };
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      output as unknown as vscode.LogOutputChannel
    );
    await restartLanguageServer(ctx);
    await restartLanguageServer(ctx);
    expect(mocks.createWatcher).toHaveBeenCalledOnce();
    expect(mocks.createWatcher).toHaveBeenCalledWith(
      "**/{*.bzl,*.scl,*.bxl,*.star,*.starlark,*.sky,*.skyi,*.axl,*.ipd,*.plz,*.pconf,*.pinc,*.mpconf,*.BUILD,*.BUILD.bazel,BUILD,BUILD.bazel,BUILD.oss,BUILD.*.bazel,BUILD.*.oss,WORKSPACE,WORKSPACE.bazel,WORKSPACE.oss,WORKSPACE.bzlmod,WORKSPACE.*.bazel,WORKSPACE.*.oss,*MODULE.bazel,REPO.bazel,VENDOR.bazel,BUCK,.buckconfig,Tiltfile,.skylint.json,sky.toml}"
    );
    expect(mocks.options.map((option) => option.synchronize.fileEvents)).toEqual([
      mocks.watcher,
      mocks.watcher,
    ]);
    expect(mocks.watcher.dispose).not.toHaveBeenCalled();
    await ctx.dispose();
    expect(mocks.watcher.dispose).toHaveBeenCalledOnce();
    expect(output.dispose).toHaveBeenCalledOnce();
  });

  it("disposes the watcher if disposing the client fails", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn(), dispose: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    await restartLanguageServer(ctx);
    mocks.clients[0]?.dispose.mockRejectedValueOnce(new Error("dispose failed"));
    await expect(ctx.dispose()).rejects.toThrow("dispose failed");
    expect(mocks.watcher.dispose).toHaveBeenCalledOnce();
  });

  it("reports startup failure and can restart", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn(), error: vi.fn(), dispose: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    mocks.start.mockRejectedValueOnce(new Error("spawn failed"));
    await restartLanguageServer(ctx);
    expect(mocks.status.text).toContain("error");
    expect(mocks.clients[0]?.dispose).toHaveBeenCalledOnce();
    await restartLanguageServer(ctx);
    expect(mocks.clients).toHaveLength(2);
    await ctx.dispose();
  });

  it("reports construction failure and can restart", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn(), error: vi.fn(), dispose: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    mocks.construct.mockImplementationOnce(() => {
      throw new Error("invalid client configuration");
    });
    await restartLanguageServer(ctx);
    expect(mocks.status.text).toContain("error");
    await restartLanguageServer(ctx);
    expect(mocks.clients).toHaveLength(1);
    await ctx.dispose();
  });

  it("serializes concurrent restarts and disposes listeners and clients", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn(), dispose: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    let release!: () => void;
    mocks.start.mockImplementationOnce(
      async () =>
        new Promise<void>((resolve) => {
          release = resolve;
        })
    );
    const first = restartLanguageServer(ctx);
    await vi.waitFor(() => {
      expect(mocks.clients).toHaveLength(1);
    });
    const second = restartLanguageServer(ctx);
    release();
    await Promise.all([first, second]);
    expect(mocks.clients).toHaveLength(2);
    expect(mocks.clients[0]?.dispose).toHaveBeenCalledOnce();
    expect(mocks.listener.dispose).toHaveBeenCalledOnce();
    await ctx.dispose();
    expect(mocks.clients[1]?.dispose).toHaveBeenCalledOnce();
  });

  it("clears the old client when the server binary is missing", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn(), warn: vi.fn(), dispose: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    await restartLanguageServer(ctx);
    mocks.config.path = "";
    await restartLanguageServer(ctx);
    expect(ctx.client).toBeUndefined();
    expect(mocks.clients[0]?.dispose).toHaveBeenCalledOnce();
    expect(mocks.status.text).toContain("error");
    await ctx.dispose();
  });

  it("retries disposal before replacing a client when disposal fails", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn(), error: vi.fn(), dispose: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    await restartLanguageServer(ctx);
    mocks.clients[0]?.dispose.mockRejectedValueOnce(new Error("dispose failed"));
    await restartLanguageServer(ctx);
    expect(ctx.client).toBe(mocks.clients[0]);
    expect(mocks.clients).toHaveLength(1);
    await restartLanguageServer(ctx);
    expect(mocks.clients[0]?.dispose).toHaveBeenCalledTimes(2);
    expect(mocks.clients).toHaveLength(2);
    await ctx.dispose();
  });

  it("does not start queued restarts after disposal begins", async () => {
    const ctx = new ExtensionContext(
      {} as vscode.ExtensionContext,
      { info: vi.fn(), dispose: vi.fn() } as unknown as vscode.LogOutputChannel
    );
    let release!: () => void;
    mocks.start.mockImplementationOnce(
      async () =>
        new Promise<void>((resolve) => {
          release = resolve;
        })
    );
    const first = restartLanguageServer(ctx);
    await vi.waitFor(() => {
      expect(mocks.clients).toHaveLength(1);
    });
    const second = restartLanguageServer(ctx);
    const disposal = ctx.dispose();
    release();
    await Promise.all([first, second, disposal]);
    expect(mocks.clients).toHaveLength(1);
    expect(mocks.clients[0]?.dispose).toHaveBeenCalledOnce();
  });

  describe("with a server that never answers", () => {
    const createContext = (): ExtensionContext =>
      new ExtensionContext(
        {} as vscode.ExtensionContext,
        {
          info: vi.fn(),
          error: vi.fn(),
          dispose: vi.fn(),
        } as unknown as vscode.LogOutputChannel
      );
    const hang = async (): Promise<void> => new Promise<void>(() => undefined);

    it("lets restart and dispose finish without waiting for the deadline", async () => {
      const ctx = createContext();
      mocks.start.mockImplementationOnce(hang).mockImplementationOnce(hang);
      const first = restartLanguageServer(ctx);
      await vi.waitFor(() => {
        expect(mocks.clients).toHaveLength(1);
      });
      const second = restartLanguageServer(ctx);
      await first;
      await vi.waitFor(() => {
        expect(mocks.clients).toHaveLength(2);
      });
      await ctx.dispose();
      await second;
      expect(mocks.clients[0]?.dispose).toHaveBeenCalledOnce();
      expect(mocks.clients[1]?.dispose).toHaveBeenCalledOnce();
      expect(mocks.showErrorMessage).not.toHaveBeenCalled();
    });

    it("fails the start with a clear message at the deadline", async () => {
      const ctx = createContext();
      mocks.start.mockImplementationOnce(hang);
      await restartLanguageServer(ctx, 20);
      expect(mocks.status.text).toContain("error");
      expect(mocks.showErrorMessage).toHaveBeenCalledWith(
        expect.stringContaining("skyls did not answer within 0.02 seconds and was stopped")
      );
      expect(mocks.clients[0]?.dispose).toHaveBeenCalledOnce();
      expect(ctx.client).toBeUndefined();
      await ctx.dispose();
    });

    it("skips a queued start that a newer request replaced", async () => {
      const ctx = createContext();
      await Promise.all([restartLanguageServer(ctx), restartLanguageServer(ctx)]);
      expect(mocks.clients).toHaveLength(1);
      await ctx.dispose();
    });
  });
});
