import { beforeEach, describe, expect, it, vi } from "vitest";
import * as vscode from "vscode";
import { ExtensionContext } from "../context";
import { activate, deactivate } from "../extension";

const mocks = vi.hoisted(() => ({
  fileWatcher: { dispose: vi.fn() },
  directoryDeleteWatcher: { dispose: vi.fn() },
  statusBarItem: { name: "", text: "", tooltip: "", show: vi.fn(), dispose: vi.fn() },
  outputChannel: { info: vi.fn(), warn: vi.fn(), dispose: vi.fn() },
  createWatcher: vi.fn(),
  registerCommand: vi.fn(),
  createServer: vi.fn(),
  registerDebugger: vi.fn(),
  registerTests: vi.fn(),
  serverStart: vi.fn().mockResolvedValue(undefined),
  serverRestart: vi.fn().mockResolvedValue(undefined),
  serverDispose: vi.fn().mockResolvedValue(undefined),
}));

vi.mock("vscode", () => ({
  workspace: {
    createFileSystemWatcher: mocks.createWatcher,
  },
  window: {
    createOutputChannel: (): typeof mocks.outputChannel => mocks.outputChannel,
    createStatusBarItem: (): typeof mocks.statusBarItem => mocks.statusBarItem,
  },
  commands: {
    registerCommand: mocks.registerCommand,
  },
  ["Disposable"]: class {
    constructor(readonly dispose: () => void) {}
  },
  ["StatusBarAlignment"]: { ["Left"]: 1 },
}));

vi.mock("../server/client", () => ({
  createServer: mocks.createServer,
}));

vi.mock("../debug/adapter", () => ({
  registerDebugger: mocks.registerDebugger,
}));

vi.mock("../debug/testing", () => ({
  registerTests: mocks.registerTests,
}));

function makeVscodeContext(): vscode.ExtensionContext {
  return { subscriptions: [] } as unknown as vscode.ExtensionContext;
}

describe("ExtensionContext.dispose", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.createWatcher
      .mockReset()
      .mockReturnValueOnce(mocks.fileWatcher)
      .mockReturnValueOnce(mocks.directoryDeleteWatcher);
  });

  it("is idempotent across repeated dispose calls", () => {
    const extraDispose = vi.fn();
    const ctx = new ExtensionContext(
      makeVscodeContext(),
      mocks.outputChannel as unknown as vscode.LogOutputChannel
    );
    ctx.registerDisposable(new vscode.Disposable(extraDispose));

    ctx.dispose();
    ctx.dispose();

    expect(mocks.fileWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.directoryDeleteWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.outputChannel.dispose).toHaveBeenCalledOnce();
    expect(mocks.statusBarItem.dispose).toHaveBeenCalledOnce();
    expect(extraDispose).toHaveBeenCalledOnce();
  });

  it("isolates throwing disposables so remaining resources still clean up", () => {
    const firstDispose = vi.fn(() => {
      throw new Error("boom");
    });
    const secondDispose = vi.fn();
    mocks.fileWatcher.dispose.mockImplementationOnce(() => {
      throw new Error("watcher failed");
    });

    const ctx = new ExtensionContext(
      makeVscodeContext(),
      mocks.outputChannel as unknown as vscode.LogOutputChannel
    );
    ctx.registerDisposable(new vscode.Disposable(firstDispose));
    ctx.registerDisposable(new vscode.Disposable(secondDispose));

    expect(() => {
      ctx.dispose();
    }).not.toThrow();

    expect(mocks.fileWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.directoryDeleteWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.outputChannel.dispose).toHaveBeenCalledOnce();
    expect(mocks.statusBarItem.dispose).toHaveBeenCalledOnce();
    expect(firstDispose).toHaveBeenCalledOnce();
    expect(secondDispose).toHaveBeenCalledOnce();

    // A second call does not re-run previously drained disposables.
    ctx.dispose();
    expect(secondDispose).toHaveBeenCalledOnce();
  });
});

describe("extension deactivate", () => {
  beforeEach(async () => {
    await deactivate();
    vi.clearAllMocks();
    mocks.createWatcher
      .mockReset()
      .mockReturnValueOnce(mocks.fileWatcher)
      .mockReturnValueOnce(mocks.directoryDeleteWatcher);
    mocks.registerCommand.mockReturnValue({ dispose: vi.fn() });
    mocks.serverStart.mockResolvedValue(undefined);
    mocks.serverRestart.mockResolvedValue(undefined);
    mocks.serverDispose.mockResolvedValue(undefined);
    mocks.createServer.mockReturnValue({
      start: mocks.serverStart,
      restart: mocks.serverRestart,
      dispose: mocks.serverDispose,
    });
  });

  it("is a no-op when called before activation or more than once", async () => {
    await deactivate();
    expect(mocks.serverDispose).not.toHaveBeenCalled();

    activate(makeVscodeContext());
    await deactivate();
    await deactivate();

    expect(mocks.serverDispose).toHaveBeenCalledOnce();
    expect(mocks.fileWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.directoryDeleteWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.outputChannel.dispose).toHaveBeenCalledOnce();
    expect(mocks.statusBarItem.dispose).toHaveBeenCalledOnce();
  });

  it("still disposes context resources and clears running when server.dispose rejects", async () => {
    mocks.serverDispose.mockRejectedValueOnce(new Error("shutdown failed"));

    activate(makeVscodeContext());

    await expect(deactivate()).rejects.toThrow("shutdown failed");
    expect(mocks.serverDispose).toHaveBeenCalledOnce();
    expect(mocks.fileWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.directoryDeleteWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.outputChannel.dispose).toHaveBeenCalledOnce();
    expect(mocks.statusBarItem.dispose).toHaveBeenCalledOnce();

    // State was cleared before disposal, so a second deactivate is a no-op.
    await expect(deactivate()).resolves.toBeUndefined();
    expect(mocks.serverDispose).toHaveBeenCalledOnce();
  });
});
