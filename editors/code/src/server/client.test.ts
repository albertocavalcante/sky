import type { LanguageServerOptions, LaunchSpec, ServerState } from "basevsc/server";
import { homedir } from "node:os";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import { ExtensionContext } from "../context";
import { createServer } from "./client";

/* What Sky tells the library and shows for its states. lifecycle.test.ts runs real servers. */

const mocks = vi.hoisted(() => ({
  watcher: { dispose: vi.fn() },
  directoryDeleteWatcher: { dispose: vi.fn() },
  status: { text: "", tooltip: "", show: vi.fn(), dispose: vi.fn() },
  config: { path: "" },
  output: { info: vi.fn(), warn: vi.fn(), dispose: vi.fn() },
  showErrorMessage: vi.fn().mockResolvedValue(undefined),
  createWatcher: vi.fn(),
  registerProvider: vi.fn().mockReturnValue({ dispose: vi.fn() }),
  folderChange: vi.fn(),
  trusted: true,
  restart: vi.fn().mockResolvedValue({ status: "running" }),
  createLanguageServer: vi.fn(),
}));

vi.mock("vscode", () => ({
  workspace: {
    get isTrusted(): boolean {
      return mocks.trusted;
    },
    onDidChangeWorkspaceFolders: mocks.folderChange,
    createFileSystemWatcher: mocks.createWatcher,
    registerTextDocumentContentProvider: mocks.registerProvider,
    getConfiguration: (): { get: () => string } => ({ get: (): string => mocks.config.path }),
  },
  window: {
    createStatusBarItem: (): typeof mocks.status => mocks.status,
    showErrorMessage: mocks.showErrorMessage,
  },
  ["ExtensionMode"]: { ["Production"]: 1, ["Development"]: 2 },
  ["StatusBarAlignment"]: { ["Left"]: 1 },
}));
vi.mock("basevsc/server", () => ({ createLanguageServer: mocks.createLanguageServer }));

interface Setup {
  ctx: ExtensionContext;
  options: LanguageServerOptions;
  launch: () => LaunchSpec | Promise<LaunchSpec>;
  report: (state: ServerState) => void;
}

function setUp(extensionMode = 1): Setup {
  let options!: LanguageServerOptions;
  let report!: (state: ServerState) => void;
  mocks.createLanguageServer.mockImplementationOnce((given: LanguageServerOptions) => {
    options = given;
    return {
      restart: mocks.restart,
      onDidChangeState: (listener: typeof report): void => {
        report = listener;
      },
    };
  });
  const ctx = new ExtensionContext(
    { extensionMode } as unknown as vscode.ExtensionContext,
    mocks.output as unknown as vscode.LogOutputChannel
  );
  createServer(ctx);
  const launch = (): LaunchSpec | Promise<LaunchSpec> =>
    options.launch(new AbortController().signal);
  return { ctx, options, launch, report };
}

const failed: ServerState = { status: "failed", reason: "start-failed", message: "it broke" };
const missing: ServerState = { status: "failed", reason: "not-found", message: "not found" };

describe("createServer", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.trusted = true;
    mocks.folderChange.mockReturnValue({ dispose: vi.fn() });
    mocks.config.path = "";
    mocks.createWatcher
      .mockReset()
      .mockReturnValueOnce(mocks.watcher)
      .mockReturnValueOnce(mocks.directoryDeleteWatcher);
  });

  it("runs the configured path outside the workspace, with fresh settings each time", () => {
    const { launch } = setUp();
    mocks.config.path = "/first/skyls";
    expect(launch()).toEqual({
      command: "/first/skyls",
      args: [],
      cwd: homedir(),
    });
    mocks.config.path = "/second/skyls";
    expect(launch()).toMatchObject({ command: "/second/skyls" });
  });

  it("restarts for workspace additions and removals only while trusted", () => {
    const { ctx } = setUp();
    const listener = mocks.folderChange.mock.calls[0]?.[0] as (event: unknown) => void;
    expect(listener).toBeTypeOf("function");
    listener({ added: [{}], removed: [] });
    listener({ added: [], removed: [{}] });
    expect(mocks.restart).toHaveBeenCalledTimes(2);
    mocks.trusted = false;
    listener({ added: [{}], removed: [] });
    expect(mocks.restart).toHaveBeenCalledTimes(2);
    ctx.dispose();
    expect(mocks.folderChange.mock.results[0]?.value.dispose).toHaveBeenCalledOnce();
  });

  it("runs skyls from PATH by default, and is verbose in development", () => {
    expect(setUp(2).launch()).toMatchObject({ command: "skyls", args: ["-v"] });
  });

  it("treats whitespace-only server.path as unset and trims surrounding whitespace", () => {
    const { launch, report } = setUp();
    mocks.config.path = "   \t  ";
    expect(launch()).toMatchObject({ command: "skyls", args: [], cwd: homedir() });
    report(missing);
    expect(mocks.output.warn).toHaveBeenCalledOnce();
    expect(mocks.showErrorMessage).not.toHaveBeenCalled();

    mocks.config.path = "  /custom/skyls  ";
    expect(launch()).toMatchObject({ command: "/custom/skyls", args: [], cwd: homedir() });
  });

  it("shows a server that is not installed only in the status bar and the log", () => {
    const { report } = setUp();
    report(missing);
    expect(mocks.status.text).toContain("$(error)");
    expect(mocks.status.tooltip).toContain("Install it or set 'sky-starlark.server.path'");
    expect(mocks.output.warn).toHaveBeenCalledOnce();
    expect(mocks.showErrorMessage).not.toHaveBeenCalled();
  });

  it("shows a popup for a configured path that does not exist", () => {
    const { report } = setUp();
    mocks.config.path = "/missing/skyls";
    report(missing);
    expect(mocks.showErrorMessage).toHaveBeenCalledExactlyOnceWith("Sky - Starlark: not found");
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

  it("registers one provider, advertises it on each session, and disposes it", () => {
    const { ctx, options } = setUp();
    expect(mocks.registerProvider).toHaveBeenCalledOnce();
    expect(mocks.registerProvider.mock.calls[0]?.[0]).toBe("starlark");
    const session = {} as Parameters<LanguageServerOptions["client"]>[0];
    for (let i = 0; i < 2; i++) {
      expect(options.client(session).initializationOptions).toEqual({ starlarkFileContents: true });
      expect(options.client(session).documentSelector).toEqual([
        { scheme: "file", language: "starlark" },
        { scheme: "untitled", language: "starlark" },
      ]);
    }
    const registration = mocks.registerProvider.mock.results[0]?.value as { dispose: () => void };
    ctx.dispose();
    expect(registration.dispose).toHaveBeenCalledOnce();
  });

  it("shares file and directory-delete watchers between all servers and disposes them", () => {
    const { ctx, options } = setUp();
    const session = {} as Parameters<LanguageServerOptions["client"]>[0];
    for (let i = 0; i < 2; i++) {
      expect(options.client(session).synchronize?.fileEvents).toEqual([
        mocks.watcher,
        mocks.directoryDeleteWatcher,
      ]);
    }
    expect(mocks.createWatcher).toHaveBeenCalledTimes(2);
    expect(mocks.createWatcher).toHaveBeenNthCalledWith(
      1,
      "**/{*.bzl,*.scl,*.bxl,*.star,*.starlark,*.sky,*.skyi,*.axl,*.ipd,*.plz,*.pconf,*.pinc,*.mpconf,*.BUILD,*.BUILD.bazel,*_BUILD.bazel,BUILD,BUILD.bazel,BUILD.oss,BUILD.*.bazel,BUILD.*.oss,WORKSPACE,WORKSPACE.bazel,WORKSPACE.oss,WORKSPACE.bzlmod,WORKSPACE.*.bazel,WORKSPACE.*.oss,*MODULE.bazel,.bazelignore,REPO.bazel,VENDOR.bazel,prelude_bazel,BUCK,.buckconfig,.buckroot,.buckconfig.local,.buckconfig.d,Tiltfile,.skylint.json,sky.toml}",
      false,
      false,
      true
    );
    expect(mocks.createWatcher).toHaveBeenNthCalledWith(2, "**/*", true, true, false);
    ctx.dispose();
    expect(mocks.watcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.directoryDeleteWatcher.dispose).toHaveBeenCalledOnce();
    expect(mocks.status.dispose).toHaveBeenCalledOnce();
    expect(mocks.output.dispose).toHaveBeenCalledOnce();
  });
});
