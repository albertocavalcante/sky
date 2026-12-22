import type { LanguageServerOptions, LaunchSpec, ServerState } from "basevsc/server";
import { homedir } from "node:os";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import { ExtensionContext } from "../context";
import { createServer } from "./client";

/* What Sky tells the library and shows for its states. lifecycle.test.ts runs real servers. */

const mocks = vi.hoisted(() => ({
  watcher: { dispose: vi.fn() },
  status: { text: "", tooltip: "", show: vi.fn(), dispose: vi.fn() },
  config: { path: "" },
  output: { info: vi.fn(), dispose: vi.fn() },
  showErrorMessage: vi.fn().mockResolvedValue(undefined),
  createWatcher: vi.fn(),
  findExecutable: vi.fn(),
  createLanguageServer: vi.fn(),
}));

vi.mock("vscode", () => ({
  workspace: {
    createFileSystemWatcher: mocks.createWatcher.mockReturnValue(mocks.watcher),
    getConfiguration: (): { get: () => string } => ({ get: (): string => mocks.config.path }),
  },
  window: {
    createStatusBarItem: (): typeof mocks.status => mocks.status,
    showErrorMessage: mocks.showErrorMessage,
  },
  ["ExtensionMode"]: { ["Production"]: 1, ["Development"]: 2 },
  ["StatusBarAlignment"]: { ["Left"]: 1 },
}));
vi.mock("./pathLookup", () => ({ findExecutableOnPath: mocks.findExecutable }));
vi.mock("basevsc/server", () => ({ createLanguageServer: mocks.createLanguageServer }));

interface Setup {
  ctx: ExtensionContext;
  options: LanguageServerOptions;
  launch: (signal?: AbortSignal) => Promise<LaunchSpec>;
  report: (state: ServerState) => void;
}

function setUp(extensionMode = 1): Setup {
  let options!: LanguageServerOptions;
  let report!: (state: ServerState) => void;
  mocks.createLanguageServer.mockImplementationOnce((given: LanguageServerOptions) => {
    options = given;
    return {
      onDidChangeState: (listener: typeof report): void => {
        report = listener;
      },
    };
  });
  const ctx = new ExtensionContext(
    { extensionMode } as vscode.ExtensionContext,
    mocks.output as unknown as vscode.LogOutputChannel
  );
  createServer(ctx);
  const launch = async (signal = new AbortController().signal): Promise<LaunchSpec> =>
    options.launch(signal);
  return { ctx, options, launch, report };
}

const failed: ServerState = { status: "failed", reason: "start-failed", message: "it broke" };

describe("createServer", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.config.path = "";
    mocks.findExecutable.mockResolvedValue(undefined);
  });

  it("runs the configured path outside the workspace, with fresh settings each time", async () => {
    const { launch } = setUp();
    mocks.config.path = "/first/skyls";
    await expect(launch()).resolves.toEqual({
      command: "/first/skyls",
      args: [],
      cwd: homedir(),
    });
    mocks.config.path = "/second/skyls";
    await expect(launch()).resolves.toMatchObject({ command: "/second/skyls" });
    expect(mocks.findExecutable).not.toHaveBeenCalled();
  });

  it("looks for skyls on PATH, and is verbose in development", async () => {
    mocks.findExecutable.mockResolvedValue("/bin/skyls");
    await expect(setUp(2).launch()).resolves.toMatchObject({ command: "/bin/skyls", args: ["-v"] });
  });

  it("shows a missing server only in the status bar", async () => {
    const { launch, report } = setUp();
    await expect(launch()).rejects.toThrow("'skyls' was not found");
    report(failed);
    expect(mocks.status.text).toContain("$(error)");
    expect(mocks.status.tooltip).toContain("not found");
    expect(mocks.showErrorMessage).not.toHaveBeenCalled();
  });

  it("shows a popup when a server that was missing is there but broken", async () => {
    const { launch, report } = setUp();
    await expect(launch()).rejects.toThrow("was not found");
    report(failed);
    mocks.config.path = "/broken/skyls";
    await launch();
    report(failed);
    expect(mocks.showErrorMessage).toHaveBeenCalledOnce();
  });

  it("does not take a cancelled lookup for a missing server", async () => {
    const { launch, report } = setUp();
    await expect(launch(AbortSignal.abort())).rejects.toThrow();
    report(failed);
    expect(mocks.showErrorMessage).toHaveBeenCalledOnce();
  });

  it("shows each state, and one popup for a failure", () => {
    const { report } = setUp();
    report({ status: "starting" });
    expect(mocks.status.text).toContain("$(sync~spin)");
    report({ status: "running" });
    expect(mocks.status.text).toContain("$(check)");
    report({ status: "stopping" });
    expect(mocks.status.text).toContain("$(check)");
    report({ status: "stopped" });
    expect(mocks.status.text).toContain("$(circle-slash)");
    expect(mocks.showErrorMessage).not.toHaveBeenCalled();
    report(failed);
    expect(mocks.status.text).toContain("$(error)");
    expect(mocks.showErrorMessage).toHaveBeenCalledExactlyOnceWith("Sky - Starlark: it broke");
  });

  it("shares one file watcher between all servers and disposes it", () => {
    const { ctx, options } = setUp();
    const session = {} as Parameters<LanguageServerOptions["client"]>[0];
    for (let i = 0; i < 2; i++) {
      expect(options.client(session).synchronize?.fileEvents).toBe(mocks.watcher);
    }
    expect(mocks.createWatcher).toHaveBeenCalledExactlyOnceWith(
      "**/{*.bzl,*.scl,*.bxl,*.star,*.starlark,*.sky,*.skyi,*.axl,*.ipd,*.plz,*.pconf,*.pinc,*.mpconf,*.BUILD,*.BUILD.bazel,BUILD,BUILD.bazel,BUILD.oss,BUILD.*.bazel,BUILD.*.oss,WORKSPACE,WORKSPACE.bazel,WORKSPACE.oss,WORKSPACE.bzlmod,WORKSPACE.*.bazel,WORKSPACE.*.oss,*MODULE.bazel,REPO.bazel,VENDOR.bazel,BUCK,.buckconfig,Tiltfile,.skylint.json,sky.toml}"
    );
    ctx.dispose();
    expect(mocks.watcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.status.dispose).toHaveBeenCalledOnce();
    expect(mocks.output.dispose).toHaveBeenCalledOnce();
  });
});
