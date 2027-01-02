import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import type { ExtensionContext } from "../context";
import { registerTestCodeLens } from "./codelens";
import { recheckTestPrefixes } from "./testPrefix";

const mocks = vi.hoisted(() => ({
  executeTask: vi.fn(),
  executeFile: vi.fn(),
  output: { show: vi.fn(), appendLine: vi.fn(), dispose: vi.fn() },
  cancel: vi.fn(),
  cancelDispose: vi.fn(),
  cancelled: false,
  startDebugging: vi.fn(),
  executeCommand: vi.fn(),
  showWarningMessage: vi.fn(),
  getWorkspaceFolder: vi.fn(),
  documents: [] as vscode.TextDocument[],
  trusted: true,
  remoteName: undefined as string | undefined,
  register: vi.fn(),
  fire: vi.fn(),
  configure: vi.fn(),
  enabled: undefined as boolean | undefined,
}));

vi.mock("node:child_process", () => ({ execFile: mocks.executeFile }));

vi.mock("vscode", () => ({
  ["Disposable"]: class {
    dispose = vi.fn();
  },
  ["EventEmitter"]: class {
    fire = mocks.fire;
  },
  ["Range"]: class {
    constructor(
      public startLine: number,
      public startCharacter: number,
      public endLine: number,
      public endCharacter: number
    ) {}
  },
  ["CodeLens"]: class {
    constructor(
      public range: unknown,
      public command: unknown
    ) {}
  },
  ["Uri"]: class Uri {
    scheme = "file";
    static file(path: string): Uri {
      return new Uri(path);
    }
    constructor(public fsPath: string) {}
    toString(): string {
      return this.fsPath;
    }
  },
  workspace: {
    get isTrusted(): boolean {
      return mocks.trusted;
    },
    getWorkspaceFolder: mocks.getWorkspaceFolder,
    onDidChangeConfiguration: mocks.configure,
    getConfiguration: (): object => ({
      get: (key: string, fallback?: boolean): string | boolean | undefined =>
        key === "test.codeLens" ? (mocks.enabled ?? fallback) : "",
    }),
    textDocuments: mocks.documents,
  },
  ["ProgressLocation"]: { ["Notification"]: 15 },
  window: {
    createOutputChannel: (): typeof mocks.output => mocks.output,
    withProgress: async (
      _options: unknown,
      start: (progress: unknown, token: unknown) => Promise<void>
    ): Promise<void> =>
      start(
        {},
        { isCancellationRequested: mocks.cancelled, onCancellationRequested: mocks.cancel }
      ),
    get activeTextEditor(): { document: vscode.TextDocument } | undefined {
      return mocks.documents[0] && { document: mocks.documents[0] };
    },
    showWarningMessage: mocks.showWarningMessage,
  },
  env: {
    get remoteName(): string | undefined {
      return mocks.remoteName;
    },
  },
  debug: { startDebugging: mocks.startDebugging },
  commands: { executeCommand: mocks.executeCommand },
  languages: { registerCodeLensProvider: mocks.register },
  tasks: { executeTask: mocks.executeTask },
}));

import * as vscode from "vscode";

beforeEach(() => {
  vi.resetAllMocks();
  mocks.documents.length = 0;
  mocks.cancelled = false;
  mocks.cancel.mockReturnValue({ dispose: mocks.cancelDispose });
  mocks.executeFile.mockImplementation(
    (_cmd, _args, _opts, done: (err: Error | null, out: string, errText: string) => void) => {
      done(null, "PASS  test_value", "");
    }
  );
  mocks.trusted = true;
  mocks.remoteName = undefined;
  mocks.startDebugging.mockResolvedValue(false);
});

function commandFor(name: string): (...args: unknown[]) => Promise<void> {
  const commands = new Map<string, (...args: unknown[]) => Promise<void>>();
  const ctx = {
    registerDisposable: vi.fn(),
    registerCommand: (key: string, command: (...args: unknown[]) => Promise<void>): void => {
      commands.set(key, command);
    },
  } as unknown as ExtensionContext;
  registerTestCodeLens(ctx);
  const command = commands.get(name);
  if (command === undefined) {
    throw new Error(`Missing command ${name}`);
  }
  return command;
}

describe("Run Test command", () => {
  it.each([
    ["test_value", ["/workspace with spaces/a_test.star::test_value"]],
    ["test_value_more", ["/workspace with spaces/a_test.star::test_value_more"]],
    ["prüf_a", ["/workspace with spaces/a_test.star::prüf_a"]],
    [undefined, ["/workspace with spaces/a_test.star"]],
  ])("passes a single exact selector for %s", async (name, expected) => {
    await commandFor("sky-starlark.runTest")(
      vscode.Uri.file("/workspace with spaces/a_test.star"),
      name
    );
    expect(mocks.executeTask).not.toHaveBeenCalled();
    expect(mocks.executeFile).toHaveBeenCalledOnce();
    expect(mocks.executeFile).toHaveBeenCalledWith(
      "skytest",
      ["-coverage=false", ...expected],
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
      expect.any(Function)
    );
    expect(mocks.output.appendLine).toHaveBeenCalledWith(
      expect.stringContaining("PASS  test_value")
    );
    expect(mocks.output.show).toHaveBeenCalledOnce();
    expect(mocks.cancelDispose).toHaveBeenCalledOnce();
  });

  it("runs from the selected workspace folder", async () => {
    mocks.getWorkspaceFolder.mockReturnValue({ uri: vscode.Uri.file("/workspace with spaces") });
    await commandFor("sky-starlark.runTest")(
      vscode.Uri.file("/workspace with spaces/a_test.star"),
      "test_value"
    );
    expect(mocks.executeFile.mock.calls[0]?.[2]).toMatchObject({ cwd: "/workspace with spaces" });
  });

  it("shows failures and stderr", async () => {
    mocks.executeFile.mockImplementationOnce(
      (_cmd, _args, _opts, done: (err: Error, out: string, errText: string) => void) => {
        done(new Error("exit 1"), "FAIL  test_value", "missing fixture");
      }
    );
    await commandFor("sky-starlark.runTest")(vscode.Uri.file("/a_test.star"));
    expect(mocks.output.appendLine).toHaveBeenCalledWith(
      expect.stringContaining("missing fixture")
    );
    expect(mocks.output.appendLine).toHaveBeenCalledWith(
      expect.stringContaining("FAIL  test_value")
    );
    expect(mocks.output.appendLine).toHaveBeenCalledWith(expect.stringContaining("failed"));
  });
  it("cancels only the selected process and releases its listener", async () => {
    let cancel: (() => void) | undefined;
    mocks.cancel.mockImplementation((callback: () => void) => {
      cancel = callback;
      return { dispose: mocks.cancelDispose };
    });
    mocks.executeFile.mockImplementationOnce(
      (
        _cmd,
        _args,
        options: { signal: AbortSignal },
        done: (error: Error, stdout: string, stderr: string) => void
      ) => {
        expect(options.signal.aborted).toBe(false);
        cancel?.();
        expect(options.signal.aborted).toBe(true);
        done(new Error("aborted"), "", "");
      }
    );
    await commandFor("sky-starlark.runTest")(vscode.Uri.file("/a_test.star"));
    expect(mocks.output.appendLine).toHaveBeenCalledWith(expect.stringContaining("cancelled"));
    expect(mocks.cancelDispose).toHaveBeenCalledOnce();
  });

  it("does not start a cancelled request", async () => {
    mocks.cancelled = true;
    await commandFor("sky-starlark.runTest")(vscode.Uri.file("/a_test.star"));
    expect(mocks.executeFile).not.toHaveBeenCalled();
    expect(mocks.executeTask).not.toHaveBeenCalled();
  });
});

describe("Debug Test command", () => {
  it("uses test config in a trusted local workspace, with the Run Test cwd", async () => {
    const folder = { uri: vscode.Uri.file("/workspace with spaces") };
    mocks.getWorkspaceFolder.mockReturnValue(folder);
    await commandFor("sky-starlark.debugTest")(
      vscode.Uri.file("/workspace with spaces/a_test.star"),
      "test_value"
    );
    expect(mocks.startDebugging).toHaveBeenCalledWith(
      folder,
      expect.objectContaining({
        mode: "test",
        cwd: "/workspace with spaces",
        useTestConfig: true,
        testName: "test_value",
      }),
      { suppressSaveBeforeStart: true }
    );
  });

  it("blocks debugging in an untrusted workspace", async () => {
    mocks.trusted = false;
    await commandFor("sky-starlark.debugTest")(vscode.Uri.file("/repo/a_test.star"), "test_value");
    expect(mocks.startDebugging).not.toHaveBeenCalled();
    expect(mocks.showWarningMessage).toHaveBeenCalled();
  });

  it("does not discover local-looking paths on a remote extension host", async () => {
    mocks.remoteName = "ssh-remote";
    mocks.getWorkspaceFolder.mockReturnValue({ uri: vscode.Uri.file("/remote") });
    await commandFor("sky-starlark.debugTest")(
      vscode.Uri.file("/remote/a_test.star"),
      "test_value"
    );
    const config = mocks.startDebugging.mock.calls[0]?.[1] as Record<string, unknown>;
    expect(config["useTestConfig"]).not.toBe(true);
  });

  it.each([undefined, { uri: { scheme: "vscode-remote", fsPath: "/remote" } }])(
    "does not discover config without a local workspace: %s",
    async (folder) => {
      mocks.getWorkspaceFolder.mockReturnValue(folder);
      await commandFor("sky-starlark.debugTest")(vscode.Uri.file("/tmp/a_test.star"), "test_value");
      expect(mocks.startDebugging).toHaveBeenCalledOnce();
      const config = mocks.startDebugging.mock.calls[0]?.[1] as Record<string, unknown>;
      expect(config["useTestConfig"]).not.toBe(true);
    }
  );
});

it.each([undefined, false])("skips reading test files when Sky CodeLens is %s", (enabled) => {
  registerTestCodeLens({
    registerCommand: vi.fn(),
    registerDisposable: vi.fn(),
  } as unknown as ExtensionContext);
  const provider = mocks.register.mock.calls.at(-1)?.[1] as vscode.CodeLensProvider;
  const getText = vi.fn(() => "");
  mocks.enabled = enabled;
  try {
    mocks.configure.mock.calls.at(-1)?.[0]({
      affectsConfiguration: (key: string): boolean => key === "sky-starlark.test.codeLens",
    });
    expect(mocks.fire).toHaveBeenCalledOnce();
    expect(
      provider.provideCodeLenses(
        {
          uri: vscode.Uri.file("/a_test.star"),
          version: 1,
          getText,
        } as unknown as vscode.TextDocument,
        {} as vscode.CancellationToken
      )
    ).toEqual([]);
    expect(getText).not.toHaveBeenCalled();
  } finally {
    mocks.enabled = undefined;
  }
});

it("shows inline actions when Sky CodeLens is on", () => {
  registerTestCodeLens({
    registerCommand: vi.fn(),
    registerDisposable: vi.fn(),
  } as unknown as ExtensionContext);
  const provider = mocks.register.mock.calls.at(-1)?.[1] as vscode.CodeLensProvider;
  mocks.enabled = true;
  try {
    const lenses = provider.provideCodeLenses(
      {
        uri: vscode.Uri.file("/a_test.star"),
        version: 1,
        getText: () => "def test_plain():\n    pass\n\ndef test_fixture(tmp):\n    pass\n",
      } as unknown as vscode.TextDocument,
      {} as vscode.CancellationToken
    ) as vscode.CodeLens[];
    const uri = vscode.Uri.file("/a_test.star");
    expect(lenses.map((lens) => lens.command)).toMatchObject([
      { command: "sky-starlark.runTest", arguments: [uri, "test_plain"] },
      { command: "sky-starlark.debugTest", arguments: [uri, "test_plain"] },
      { command: "sky-starlark.runTest", arguments: [uri, "test_fixture"] },
    ]);
  } finally {
    mocks.enabled = undefined;
  }
});

it.each([
  ["a local folder", undefined, ["runTest", "debugTest"]],
  ["a remote host, where skydap does not read the config", "ssh-remote", ["runTest"]],
])("follows a configured prefix in %s", (_name, remoteName, commands) => {
  const root = mkdtempSync(join(tmpdir(), "sky-lens-"));
  try {
    mkdirSync(join(root, ".git"));
    mocks.remoteName = remoteName;
    mocks.getWorkspaceFolder.mockReturnValue({ uri: vscode.Uri.file(root) });
    mocks.enabled = true;
    registerTestCodeLens({
      registerCommand: vi.fn(),
      registerDisposable: vi.fn(),
    } as unknown as ExtensionContext);
    const provider = mocks.register.mock.calls.at(-1)?.[1] as vscode.CodeLensProvider;
    const document = {
      uri: vscode.Uri.file(join(root, "a_test.star")),
      version: 1,
      getText: () => "def check_a():\n    pass\n",
    } as unknown as vscode.TextDocument;
    const lenses = (): string[] =>
      (
        provider.provideCodeLenses(document, {} as vscode.CancellationToken) as vscode.CodeLens[]
      ).map(({ command }) => command?.command.replace("sky-starlark.", "") ?? "");
    expect(lenses()).toEqual([]);
    writeFileSync(join(root, "sky.toml"), '[test]\nprefix = "check_"\n');
    mocks.fire.mockClear();
    recheckTestPrefixes();
    expect(mocks.fire).toHaveBeenCalled();
    expect(lenses()).toEqual(commands);
  } finally {
    mocks.enabled = undefined;
    rmSync(root, { recursive: true, force: true });
  }
});

describe.each(["sky-starlark.runTest", "sky-starlark.debugTest"])("%s target", (command) => {
  function open(
    path: string,
    scheme = "file"
  ): {
    uri: vscode.Uri;
    save: Mock<() => Promise<boolean>>;
    isDirty: boolean;
    isClosed: boolean;
  } {
    const uri = Object.assign(vscode.Uri.file(path), { scheme });
    const save = vi.fn(async () => {
      document.isDirty = false;
      return Promise.resolve(true);
    });
    const document = { uri, save, isDirty: true, isClosed: false, languageId: "starlark" };
    mocks.documents.push(document as unknown as vscode.TextDocument);
    return document;
  }

  function expectStopped(): void {
    expect(mocks.executeFile).not.toHaveBeenCalled();
    expect(mocks.executeTask).not.toHaveBeenCalled();
    expect(mocks.startDebugging).not.toHaveBeenCalled();
    expect(mocks.showWarningMessage).toHaveBeenCalled();
  }

  it.each([
    ["/note.txt", "file"],
    ["/helper.star", "file"],
    ["/test_new.star", "untitled"],
    ["/test_lib.star", "starlark"],
  ])("rejects %s (%s) before saving or launching", async (path, scheme) => {
    const doc = open(path, scheme);
    const invoke = commandFor(command);
    await invoke();
    await invoke(doc.uri, "test_value");
    expect(doc.save).not.toHaveBeenCalled();
    expectStopped();
  });

  it("does not fall back to the active test for invalid arguments", async () => {
    const doc = open("/test_real.star");
    const invoke = commandFor(command);
    await invoke("/other.star");
    await invoke(vscode.Uri.file("/note.txt"));
    await invoke(doc.uri, {});
    await invoke(doc.uri, "");
    expect(doc.save).not.toHaveBeenCalled();
    expectStopped();
  });

  it("requires trust before saving", async () => {
    mocks.trusted = false;
    const doc = open("/test_a.star");
    await commandFor(command)();
    expect(doc.save).not.toHaveBeenCalled();
    expectStopped();
  });

  it("needs an editor or an explicit test URI", async () => {
    await commandFor(command)();
    expectStopped();
  });

  it.each(["refused", "failed", "edited", "closed"])("stops when a save is %s", async (state) => {
    const doc = open("/test_real.star");
    doc.save.mockImplementation(async () => {
      if (state === "failed") {
        return Promise.reject(new Error("disk full"));
      }
      doc.isClosed = state === "closed";
      doc.isDirty = state === "edited";
      return Promise.resolve(state !== "refused");
    });
    await commandFor(command)();
    expect(doc.save).toHaveBeenCalledOnce();
    expectStopped();
  });

  it("saves only the selected test before launching", async () => {
    const unrelated = open("/note.txt");
    const selected = open("/real_test.star");
    await commandFor(command)(selected.uri, "test_value");
    expect(unrelated.save).not.toHaveBeenCalled();
    expect(selected.save).toHaveBeenCalledOnce();
    expect(
      command.endsWith("runTest") ? mocks.executeFile : mocks.startDebugging
    ).toHaveBeenCalledOnce();
  });
});
