import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { documentTests } from "./discovery";
import { registerTests } from "./testing";

const mocks = vi.hoisted(() => ({
  execute:
    vi.fn<
      (
        cmd: string,
        args: string[],
        opts: { signal: AbortSignal },
        done: (err: unknown, stdout: string, stderr: string) => void
      ) => void
    >(),
  items: new Map<string, vscode.TestItem>(),
  roots: new Map<string, vscode.TestItem>(),
  controller: {} as vscode.TestController,
  path: vi.fn(),
  find: vi.fn(),
  read: vi.fn(),
  changeFile: vi.fn(),
  deleteFile: vi.fn(),
  run: {
    started: vi.fn(),
    passed: vi.fn(),
    failed: vi.fn(),
    errored: vi.fn(),
    skipped: vi.fn(),
    appendOutput: vi.fn(),
    end: vi.fn(),
    token: {
      isCancellationRequested: false,
      onCancellationRequested: vi.fn((_callback: (event: unknown) => void) => ({
        dispose: vi.fn(),
      })),
    },
  },
  debug: vi.fn(),
  canDebug: vi.fn(() => true),
  prefix: vi.fn(() => "test_"),
  onPrefix: vi.fn<(ctx: unknown, listener: () => void) => void>(),
  recheck: vi.fn(),
  watchPrefixes: vi.fn(),
  profile: vi.fn(),
  publish: vi.fn(),
  noteThresholdMiss: vi.fn(),
  collect: vi.fn(
    async (_uri: vscode.Uri, _cwd: string, invoke: (profile: string) => Promise<unknown>) => {
      await invoke("private.json");
      return 1;
    }
  ),
  invalidate: vi.fn(),
  open: vi.fn(),
  change: vi.fn(),
  close: vi.fn(),
  document: {
    uri: {
      scheme: "file",
      fsPath: "/a b/image_test.star",
      toString: (): string => "file:///a%20b/image_test.star",
    },
    languageId: "starlark",
    lineCount: 5,
    version: 1,
    isDirty: false,
    isClosed: false,
    lineAt: (): { text: string } => ({ text: "def test_tag():" }),
    getText: (): string => "def test_tag():\n    pass\n\ndef test_tag_more():\n    pass",
    save: vi.fn(),
  },
}));

vi.mock("./workspaceTests", () => ({
  workspacePath: mocks.path,
  findTestFiles: mocks.find,
  readTestFile: mocks.read,
}));
vi.mock("./coverage", () => ({
  ["CoverageRun"]: class {
    collect = mocks.collect;
    publish = mocks.publish;
    noteThresholdMiss = mocks.noteThresholdMiss;
  },
  loadDetailedCoverage: vi.fn(),
}));
vi.mock("./testDebug", () => ({ debugTest: mocks.debug, canDebugTest: mocks.canDebug }));
vi.mock("./testPrefix", () => ({
  testPrefix: mocks.prefix,
  onTestPrefixChange: mocks.onPrefix,
  recheckTestPrefixes: mocks.recheck,
  watchTestPrefixes: mocks.watchPrefixes,
}));
vi.mock("node:child_process", () => ({ execFile: mocks.execute }));
vi.mock("vscode", () => ({
  ["Disposable"]: class {
    dispose = vi.fn();
  },
  ["CancellationTokenSource"]: class {
    token = mocks.run.token;
    cancel = vi.fn();
    dispose = vi.fn();
  },
  ["TestRunRequest"]: class {
    constructor(
      public include?: vscode.TestItem[],
      public exclude?: vscode.TestItem[]
    ) {}
  },
  ["TestTag"]: class {
    constructor(public id: string) {}
  },
  ["TestRunProfileKind"]: { ["Run"]: 1, ["Debug"]: 2, ["Coverage"]: 3 },
  ["TestMessage"]: class {
    constructor(public message: string) {}
    static diff(message: string, expectedOutput: string, actualOutput: string): object {
      return { message, expectedOutput, actualOutput };
    }
  },
  ["Location"]: class {
    constructor(
      public uri: vscode.Uri,
      public range: vscode.Range
    ) {}
  },
  ["Range"]: class {
    start: { line: number };
    end: { character: number };
    constructor(
      public line: number,
      _character: number,
      _endLine: number,
      end: number
    ) {
      this.start = { line };
      this.end = { character: end };
    }
  },
  workspace: {
    textDocuments: [mocks.document],
    onDidChangeWorkspaceFolders: vi.fn(),
    isTrusted: true,
    onDidOpenTextDocument: mocks.open,
    onDidChangeTextDocument: mocks.change,
    onDidCloseTextDocument: mocks.close,
    asRelativePath: (): string => "image_test.star",
    getWorkspaceFolder: (): object => ({ uri: { fsPath: "/a b" } }),
    getConfiguration: (): object => ({ get: (): string => "/bin/skytest" }),
  },
  tests: {
    createTestController: (): object =>
      Object.assign(mocks.controller, {
        items: {
          add: (item: vscode.TestItem): object => mocks.roots.set(item.id, item),
          delete: (id: string): boolean => mocks.roots.delete(id),
        },
        createTestItem: (id: string, label: string, uri: vscode.Uri): object => ({
          id,
          label,
          uri,
          tags: [],
          children: {
            add: (child: vscode.TestItem): object => mocks.items.set(child.id, child),
            delete: (key: string): boolean => mocks.items.delete(key),
          },
        }),
        createRunProfile: mocks.profile,
        createTestRun: (): object => mocks.run,
        invalidateTestResults: mocks.invalidate,
      }),
  },
}));

const { document, items, run, execute } = mocks;
const ok = JSON.stringify({ results: [{ tests: [{ name: "test_tag", passed: true }] }] });

async function start(include?: vscode.TestItem[], exclude?: vscode.TestItem[]): Promise<void> {
  const handler = mocks.profile.mock.calls[0]?.[2] as vscode.TestRunProfile["runHandler"];
  await handler(new vscode.TestRunRequest(include, exclude), run.token);
}

describe("VS Code Testing", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    document.version++;
    execute.mockReset();
    mocks.change.mockImplementation(() => ({ dispose: vi.fn() }));
    mocks.profile.mockImplementation(() => ({}));
    items.clear();
    mocks.roots.clear();
    mocks.find.mockResolvedValue([]);
    document.isDirty = false;
    run.token.isCancellationRequested = false;
    registerTests({
      registerCommand: vi.fn(),
      registerDisposable: vi.fn(),
      fileWatcher: { onDidChange: mocks.changeFile, onDidCreate: vi.fn() },
      directoryDeleteWatcher: { onDidDelete: mocks.deleteFile },
    } as unknown as ExtensionContext);
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  function edit(): void {
    document.version++;
    mocks.change.mock.calls[0]?.[0]({ document, contentChanges: [{}] });
  }

  const other = {
    scheme: "file",
    fsPath: "/a b/test_closed.star",
    toString: (): "file:///suite/closed_test.star" => "file:///suite/closed_test.star",
  };
  const closed = { spans: [{ name: "test_tag", line: 0, hasParams: false }], lineLengths: [15, 8] };
  it("does no search on open, refreshes only names, and runs just the expanded closed file", async () => {
    expect(mocks.find).not.toHaveBeenCalled();
    mocks.find.mockResolvedValue([document.uri, other]);
    await mocks.controller.refreshHandler?.(run.token);
    expect(mocks.read).not.toHaveBeenCalled();
    expect(mocks.roots.size).toBe(2);
    const root = mocks.roots.get(other.toString());
    expect(root?.canResolveChildren).toBe(true);
    mocks.read.mockResolvedValue(closed);
    await mocks.controller.resolveHandler?.(root);
    expect(mocks.read).toHaveBeenCalledOnce();
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(null, ok, "");
    });
    if (!root) {
      throw new Error("missing suite");
    }
    await start([root]);
    expect(mocks.path).toHaveBeenCalledWith(other);
    expect(execute.mock.calls[0]?.[1]).toEqual([
      "-json",
      "-coverage=false",
      "/a b/test_closed.star::test_tag",
    ]);
    expect(run.passed).toHaveBeenCalledOnce();
  });

  it("does not read unrelated files for a single selection among 1,000 discovered files", async () => {
    const paths = Array.from({ length: 1000 }, (_, index) => ({
      ...other,
      fsPath: "/a b/" + String(index) + "_test.star",
      toString: (): string => "file:///suite/" + String(index) + "_test.star",
    }));
    mocks.find.mockResolvedValue(paths);
    await mocks.controller.refreshHandler?.(run.token);
    expect(mocks.roots.size).toBe(1001);
    expect(mocks.read).not.toHaveBeenCalled();
    const target = mocks.roots.get("file:///suite/543_test.star");
    if (!target) {
      throw new Error("missing file");
    }
    mocks.read.mockResolvedValue(closed);
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(null, ok, "");
    });
    await start([target]);
    expect(mocks.read).toHaveBeenCalledOnce();
    expect(execute).toHaveBeenCalledOnce();
    expect(execute.mock.calls[0]?.[1]).toEqual([
      "-json",
      "-coverage=false",
      "/a b/543_test.star::test_tag",
    ]);
  });

  it("never runs a closed file if its path changed since it was expanded", async () => {
    mocks.find.mockResolvedValue([other]);
    await mocks.controller.refreshHandler?.(run.token);
    const root = mocks.roots.get(other.toString());
    if (!root) {
      throw new Error("missing file");
    }
    mocks.read.mockResolvedValue(closed);
    await mocks.controller.resolveHandler?.(root);
    mocks.path.mockRejectedValueOnce(new Error("Linked parent"));
    await start([root]);
    expect(execute).not.toHaveBeenCalled();
    expect(run.errored).toHaveBeenCalledOnce();
  });

  it("keeps the open buffer when an older disk read finishes", async () => {
    mocks.find.mockResolvedValue([other]);
    await mocks.controller.refreshHandler?.(run.token);
    let resume!: (value: typeof closed) => void;
    mocks.read.mockReturnValueOnce(
      new Promise<typeof closed>((resolve) => {
        resume = resolve;
      })
    );
    const loading = mocks.controller.resolveHandler?.(mocks.roots.get(other.toString()));
    mocks.open.mock.calls[0]?.[0]({
      ...document,
      uri: other,
      getText: () => "def test_live():\n    pass",
    });
    resume(closed);
    await loading;
    expect(
      [...items.values()].filter((item) => item.uri === other).map((item) => item.label)
    ).toEqual(["test_live"]);
  });

  it("ignores unrelated deletes while searching and removes deleted directories", async () => {
    mocks.find.mockResolvedValue([other]);
    const refreshing = mocks.controller.refreshHandler?.(run.token);
    mocks.deleteFile.mock.calls.at(-1)?.[0]({ toString: () => "file:///unrelated" });
    await refreshing;
    expect(mocks.roots.has(other.toString())).toBe(true);
    mocks.deleteFile.mock.calls.at(-1)?.[0]({ toString: () => "file:///suite" });
    expect(mocks.roots.has(other.toString())).toBe(false);
  });

  it("ignores an older refresh completing after a newer refresh", async () => {
    let resume!: (value: (typeof other)[]) => void;
    mocks.find.mockReturnValueOnce(
      new Promise<(typeof other)[]>((resolve) => {
        resume = resolve;
      })
    );
    const loading = mocks.controller.refreshHandler?.(run.token);
    await mocks.controller.refreshHandler?.(run.token);
    resume([other]);
    await loading;
    expect(mocks.roots.size).toBe(1);
  });

  it("rechecks prefixes on refresh and reloads open and closed files when they change", async () => {
    expect(mocks.watchPrefixes).toHaveBeenCalledOnce();
    mocks.find.mockResolvedValue([other]);
    await mocks.controller.refreshHandler?.(run.token);
    expect(mocks.recheck).toHaveBeenCalledOnce();
    const root = mocks.roots.get(other.toString());
    mocks.read.mockResolvedValue(closed);
    await mocks.controller.resolveHandler?.(root);
    expect(root?.canResolveChildren).toBe(false);
    const open = (): string[] =>
      [...items.values()].filter((item) => item.uri === document.uri).map((item) => item.label);
    expect(open()).toEqual(["test_tag", "test_tag_more"]);

    mocks.prefix.mockReturnValue("test_tag_");
    try {
      mocks.onPrefix.mock.calls[0]?.[1]();
      expect(open()).toEqual(["test_tag_more"]);
      expect(root?.canResolveChildren).toBe(true);
      expect(mocks.roots.has(other.toString())).toBe(true);
    } finally {
      mocks.prefix.mockReturnValue("test_");
    }
  });

  it("offers no debugging where skydap would refuse the test name", () => {
    mocks.canDebug.mockReturnValue(false);
    try {
      edit();
      vi.runAllTimers();
      expect([...items.values()].map((item) => item.tags)).toEqual([[], []]);
    } finally {
      mocks.canDebug.mockReturnValue(true);
    }
  });

  it("does not put back a deleted file when an earlier read completes", async () => {
    mocks.find.mockResolvedValue([other]);
    await mocks.controller.refreshHandler?.(run.token);
    const root = mocks.roots.get(other.toString());
    let resume!: (value: typeof closed) => void;
    mocks.read.mockReturnValueOnce(
      new Promise<typeof closed>((resolve) => {
        resume = resolve;
      })
    );
    const loading = mocks.controller.resolveHandler?.(root);
    mocks.deleteFile.mock.calls.at(-1)?.[0](other);
    resume(closed);
    await loading;
    expect(mocks.roots.has(other.toString())).toBe(false);
    expect(items.size).toBe(2);
  });

  it.each([0, 1])(
    "debug profile uses the actual exit code %i and only supports zero-argument tests",
    async (code) => {
      vi.spyOn(document, "getText").mockReturnValue(
        "def test_tag():\n    pass\ndef test_tag_more(fixture):\n    pass"
      );
      edit();
      vi.runAllTimers();
      const [eligible, other] = items.values();
      const profile = mocks.profile.mock.calls.find(
        (call) => call[1] === vscode.TestRunProfileKind.Debug
      );
      expect(profile).toBeDefined();
      expect(eligible?.tags).toEqual([profile?.[4]]);
      expect(other?.tags).toEqual([]);
      mocks.debug.mockResolvedValueOnce(code);
      const handler = profile?.[2] as vscode.TestRunProfile["runHandler"];
      await handler(new vscode.TestRunRequest(), run.token);
      expect(mocks.debug).toHaveBeenCalledExactlyOnceWith(
        document.uri,
        "test_tag",
        expect.any(AbortSignal),
        run
      );
      expect(execute).not.toHaveBeenCalled();
      expect(run.passed).toHaveBeenCalledTimes(code === 0 ? 1 : 0);
      expect(run.failed).toHaveBeenCalledTimes(code === 0 ? 0 : 1);
      expect(run.end).toHaveBeenCalledOnce();
    }
  );

  it("shares a scan with a second consumer and rescans a reopened URI", () => {
    const read = vi.spyOn(document, "getText");
    edit();
    const current = document as unknown as vscode.TextDocument;
    const first = documentTests(current);
    vi.runAllTimers();
    expect(documentTests(current)).toBe(first);
    expect(read).toHaveBeenCalledOnce();
    documentTests({ ...document } as unknown as vscode.TextDocument);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("invalidates once and scans once for a burst of edits, retaining unchanged items", () => {
    const seen = [...items.values()];
    const read = vi.spyOn(document, "getText");
    for (let i = 0; i < 20; i++) {
      edit();
    }
    expect(mocks.invalidate).toHaveBeenCalledExactlyOnceWith(seen);
    expect(read).not.toHaveBeenCalled();
    vi.runAllTimers();
    expect(read).toHaveBeenCalledOnce();
    expect([...items.values()][0]).toBe(seen[0]);
  });

  it("flushes pending edits before running and never runs a renamed selection", async () => {
    const selected = [...items.values()].slice(0, 1);
    vi.spyOn(document, "getText").mockReturnValue("def test_new():\n    pass");
    edit();
    await start(selected);
    expect(execute).not.toHaveBeenCalled();
    expect([...items.values()]).toMatchObject([{ label: "test_new" }]);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("cancels scheduled scans on close", () => {
    edit();
    mocks.close.mock.calls[0]?.[0](document);
    expect(vi.getTimerCount()).toBe(0);
    vi.runAllTimers();
    expect(items.size).toBe(0);
  });

  it("places actions on the definitions and removes renamed and closed tests", () => {
    expect([...items.values()]).toMatchObject([
      { label: "test_tag", range: { line: 0 } },
      { label: "test_tag_more", range: { line: 3 } },
    ]);
    const original = document.getText;
    document.getText = (): string => "\ndef test_other():\n    pass";
    edit();
    vi.runAllTimers();
    document.getText = original;
    expect([...items.values()]).toMatchObject([{ label: "test_other", range: { line: 1 } }]);
    mocks.close.mock.calls[0]?.[0](document);
    expect(items.size).toBe(0);
  });

  it("runs just the selected function, even with spaces and a near match", async () => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(null, ok, "");
    });
    await start([...items.values()].slice(0, 1));
    expect(execute).toHaveBeenCalledExactlyOnceWith(
      "/bin/skytest",
      ["-json", "-coverage=false", "/a b/image_test.star::test_tag"],
      expect.objectContaining({ cwd: "/a b" }),
      expect.any(Function)
    );
    expect(run.passed).toHaveBeenCalledOnce();
    expect(run.appendOutput).toHaveBeenCalledWith(
      "PASS  test_tag\r\n",
      undefined,
      expect.anything()
    );
    expect(run.end).toHaveBeenCalledOnce();
  });

  it("only collects coverage on request and preserves exact selection", async () => {
    const index = mocks.profile.mock.calls.findIndex(
      (args) => args[1] === vscode.TestRunProfileKind.Coverage
    );
    const handler = mocks.profile.mock.calls[index]?.[2] as vscode.TestRunProfile["runHandler"];
    expect(handler).toBeDefined();
    expect(mocks.profile.mock.results[index]?.value).toHaveProperty("loadDetailedCoverage");
    expect(mocks.collect).not.toHaveBeenCalled();
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(null, ok, "warning\nskytest: coverage written to private.json\n");
    });
    await handler(new vscode.TestRunRequest([...items.values()].slice(0, 1)), run.token);
    expect(execute.mock.calls[0]?.[1]).toEqual([
      "-json",
      "-coverage",
      "-coverprofile=private.json",
      "/a b/image_test.star::test_tag",
    ]);
    expect(run.passed).toHaveBeenCalledOnce();
    expect(run.appendOutput.mock.calls[0]?.[0]).toBe("warning\r\n");
    expect(mocks.publish).toHaveBeenCalledWith(run);
    expect(run.end).toHaveBeenCalledOnce();
  });

  it("keeps a passing selection when its coverage misses the threshold", async () => {
    const profile = mocks.profile.mock.calls.find(
      (args) => args[1] === vscode.TestRunProfileKind.Coverage
    );
    const handler = profile?.[2] as vscode.TestRunProfile["runHandler"];
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        ok,
        "skytest: coverage written to private.json\nskytest: coverage 77.8% is below threshold 100.0%\n"
      );
    });
    await handler(new vscode.TestRunRequest([...items.values()].slice(0, 1)), run.token);
    expect(run.passed).toHaveBeenCalledOnce();
    expect(run.errored).not.toHaveBeenCalled();
    expect(run.appendOutput).toHaveBeenCalledWith(expect.stringContaining("77.8%"));
    expect(run.appendOutput).toHaveBeenCalledWith(expect.stringContaining("not a suite result"));
  });

  it("does not accept a threshold result without a readable coverage profile", async () => {
    mocks.collect.mockImplementationOnce(async (_uri, _cwd, invoke) => {
      await invoke("private.json");
      throw new Error("profile write failed");
    });
    const profile = mocks.profile.mock.calls.find(
      (args) => args[1] === vscode.TestRunProfileKind.Coverage
    );
    const handler = profile?.[2] as vscode.TestRunProfile["runHandler"];
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done({ code: 1 }, ok, "skytest: coverage 77.8% is below threshold 100.0%");
    });
    await handler(new vscode.TestRunRequest([...items.values()].slice(0, 1)), run.token);
    expect(run.passed).not.toHaveBeenCalled();
    expect(run.errored).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ message: "profile write failed" })
    );
    expect(mocks.noteThresholdMiss).not.toHaveBeenCalled();
    expect(run.appendOutput).not.toHaveBeenCalledWith(expect.stringContaining("77.8%"));
  });

  it("reports each file's threshold miss without inventing a suite failure", async () => {
    const other = {
      ...document,
      uri: {
        ...document.uri,
        fsPath: "/other/test_more.star",
        toString: (): string => "file:///other/test_more.star",
      },
    };
    mocks.open.mock.calls[0]?.[0](other);
    const profile = mocks.profile.mock.calls.find(
      (args) => args[1] === vscode.TestRunProfileKind.Coverage
    );
    const handler = profile?.[2] as vscode.TestRunProfile["runHandler"];
    execute.mockImplementation((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({
          results: [
            {
              tests: [
                { name: "test_tag", passed: true },
                { name: "test_tag_more", passed: true },
              ],
            },
          ],
        }),
        "skytest: coverage 50.0% is below threshold 100.0%"
      );
    });
    await handler(new vscode.TestRunRequest(), run.token);
    expect(run.passed).toHaveBeenCalledTimes(4);
    expect(run.errored).not.toHaveBeenCalled();
    expect(mocks.noteThresholdMiss).toHaveBeenCalledTimes(2);
    expect(run.appendOutput).toHaveBeenCalledWith(expect.stringContaining("/a b/image_test.star"));
    expect(run.appendOutput).toHaveBeenCalledWith(expect.stringContaining("/other/test_more.star"));
  });

  it.each([
    { name: "test_tag", passed: false, error: "broken" },
    { name: "test_tag", passed: false, skipped: true },
  ])("preserves a test outcome alongside a threshold miss: %o", async (result) => {
    const profile = mocks.profile.mock.calls.find(
      (args) => args[1] === vscode.TestRunProfileKind.Coverage
    );
    const handler = profile?.[2] as vscode.TestRunProfile["runHandler"];
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({ results: [{ tests: [result] }] }),
        "skytest: coverage written to private.json\nskytest: coverage 77.8% is below threshold 100.0%\n"
      );
    });
    await handler(new vscode.TestRunRequest([...items.values()].slice(0, 1)), run.token);
    expect(result.skipped === true ? run.skipped : run.failed).toHaveBeenCalledOnce();
    expect(run.errored).not.toHaveBeenCalled();
  });

  it.each([
    [2, ok, "skytest: coverage 77.8% is below threshold 100.0%"],
    [1, ok, "skytest: coverage 77.8% is below threshold 100.0%\nskytest: coverage: write failed"],
    [1, "not json", "skytest: coverage 77.8% is below threshold 100.0%"],
  ])("does not hide other runner errors (%s)", async (code, stdout, stderr) => {
    const profile = mocks.profile.mock.calls.find(
      (args) => args[1] === vscode.TestRunProfileKind.Coverage
    );
    const handler = profile?.[2] as vscode.TestRunProfile["runHandler"];
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done({ code }, stdout, stderr);
    });
    await handler(new vscode.TestRunRequest([...items.values()].slice(0, 1)), run.token);
    expect(run.errored).toHaveBeenCalledOnce();
    expect(run.passed).not.toHaveBeenCalled();
  });

  it("keeps a real failure when skytest did not write a coverage profile", async () => {
    mocks.collect.mockImplementationOnce(async (_uri, _cwd, invoke) => {
      await invoke("private.json");
      throw new Error("missing profile");
    });
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({
          results: [{ tests: [{ name: "test_tag", passed: false, error: "expected 3" }] }],
        }),
        ""
      );
    });
    const profile = mocks.profile.mock.calls.find(
      (args) => args[1] === vscode.TestRunProfileKind.Coverage
    );
    const handler = profile?.[2] as vscode.TestRunProfile["runHandler"];
    await handler(new vscode.TestRunRequest([...items.values()].slice(0, 1)), run.token);
    expect(run.failed).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ message: "expected 3" })
    );
    expect(run.errored).not.toHaveBeenCalled();
    expect(run.appendOutput).toHaveBeenCalledWith(expect.stringContaining("Coverage unavailable"));
  });

  it("links the failing line and shows expected before actual without parsing assertion text", async () => {
    const first = [...items.values()].slice(0, 1);
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({
          results: [
            {
              tests: [
                {
                  name: "test_tag",
                  passed: false,
                  error: "Traceback",
                  line: 2,
                  expected: '"c"',
                  actual: '"a == b"',
                },
              ],
            },
          ],
        }),
        ""
      );
    });
    await start(first);
    expect(run.failed.mock.calls[0]?.[1]).toMatchObject({
      message: "Traceback",
      expectedOutput: '"c"',
      actualOutput: '"a == b"',
      location: { uri: document.uri, range: { line: 1, end: { character: 0 } } },
    });
  });

  it("keeps individual failures but ignores malformed locations and partial comparisons", async () => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({
          results: [
            {
              tests: [
                { name: "test_tag[a]", passed: false, error: "first", line: 200, actual: "1" },
                { name: "test_tag[b]", passed: false, error: "second", line: -1, expected: "2" },
              ],
            },
          ],
        }),
        ""
      );
    });
    await start([...items.values()].slice(0, 1));
    expect(run.failed.mock.calls[0]?.[1]).toEqual([{ message: "first" }, { message: "second" }]);
  });

  it("shares one file run and reports mixed fixture results per function", async () => {
    const [first, second] = items.values();
    execute.mockImplementation((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({
          results: [
            {
              tests: [
                { name: "test_tag", passed: true },
                { name: "test_tag_more[a]", passed: true },
                { name: "test_tag_more[b]", passed: false, error: "shared value changed" },
              ],
            },
          ],
        }),
        ""
      );
    });
    await start();
    expect(execute).toHaveBeenCalledExactlyOnceWith(
      "/bin/skytest",
      [
        "-json",
        "-coverage=false",
        "/a b/image_test.star::test_tag",
        "/a b/image_test.star::test_tag_more",
      ],
      expect.objectContaining({ cwd: "/a b" }),
      expect.any(Function)
    );
    expect(run.passed).toHaveBeenCalledWith(first);
    expect(run.failed).toHaveBeenCalledWith(
      second,
      expect.objectContaining({ message: "shared value changed" })
    );
    expect(run.errored).not.toHaveBeenCalled();
  });

  it("does not broaden an empty selection or duplicate a selected test", async () => {
    await start([]);
    expect(execute).not.toHaveBeenCalled();
    const one = [...items.values()].slice(0, 1);
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(null, ok, "");
    });
    await start([...one, ...one]);
    expect(run.passed).toHaveBeenCalledOnce();
    expect(execute.mock.calls[0]?.[1]).toEqual([
      "-json",
      "-coverage=false",
      "/a b/image_test.star::test_tag",
    ]);
  });

  it("does not invent passes for missing selectors in a partial report", async () => {
    execute.mockImplementation((_cmd, _args, _opts, done) => {
      done({ code: 2 }, ok, "missing selector");
    });
    await start();
    expect(run.passed).toHaveBeenCalledOnce();
    expect(run.errored).toHaveBeenCalledOnce();
  });

  it("keeps two files with matching names separate and saves once per file", async () => {
    const other = {
      ...document,
      uri: {
        ...document.uri,
        fsPath: "/other/test_more.star",
        toString: (): string => "file:///other/test_more.star",
      },
    };
    mocks.open.mock.calls[0]?.[0](other);
    document.isDirty = true;
    document.save.mockImplementationOnce(() => {
      document.isDirty = false;
      return true;
    });
    execute.mockImplementation((_cmd, _args, _opts, done) => {
      done(
        null,
        JSON.stringify({
          results: [
            {
              tests: [
                { name: "test_tag", passed: true },
                { name: "test_tag_more", passed: true },
              ],
            },
          ],
        }),
        ""
      );
    });
    await start();
    expect(document.save).toHaveBeenCalledOnce();
    expect(execute.mock.calls.map((call) => call[1])).toEqual([
      [
        "-json",
        "-coverage=false",
        "/a b/image_test.star::test_tag",
        "/a b/image_test.star::test_tag_more",
      ],
      [
        "-json",
        "-coverage=false",
        "/other/test_more.star::test_tag",
        "/other/test_more.star::test_tag_more",
      ],
    ]);
    expect(run.passed).toHaveBeenCalledTimes(4);
  });

  it("keeps large reports bounded without retrying or broadening a failed batch", async () => {
    execute.mockImplementation((_cmd, _args, _opts, done) => {
      done(
        { code: "ERR_CHILD_PROCESS_STDIO_MAXBUFFER", message: "stdout maxBuffer length exceeded" },
        "",
        ""
      );
    });
    await start();
    expect(execute).toHaveBeenCalledOnce();
    expect(execute.mock.calls[0]?.[2]).toMatchObject({ maxBuffer: 16 * 1024 * 1024 });
    expect(run.errored).toHaveBeenCalledTimes(2);
    expect(run.passed).not.toHaveBeenCalled();
  });

  it("honors exclusions and reports failures from skytest", async () => {
    const failure = JSON.stringify({
      results: [{ tests: [{ name: "test_tag", passed: false, error: "wrong tag" }] }],
    });
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done({ code: 1 }, failure, "");
    });
    await start(undefined, [...items.values()].slice(1));
    expect(execute).toHaveBeenCalledOnce();
    expect(run.failed).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ message: expect.stringContaining("wrong tag") })
    );
    expect(run.passed).not.toHaveBeenCalled();
  });

  it.each(["empty selection", "missing tool"])("never passes on %s", async (problem) => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(problem === "missing tool" ? new Error("ENOENT") : null, '{"results":[]}', "");
    });
    await start();
    expect(run.errored).toHaveBeenCalledTimes(2);
    expect(run.passed).not.toHaveBeenCalled();
  });

  it("does not execute after an unsuccessful save", async () => {
    document.isDirty = true;
    document.save.mockResolvedValue(false);
    await start();
    expect(execute).not.toHaveBeenCalled();
    expect(run.errored).toHaveBeenCalled();
  });

  it("ignores results for an edited document", async () => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      document.version++;
      done(null, ok, "");
    });
    await start([...items.values()].slice(0, 1));
    expect(run.passed).not.toHaveBeenCalled();
    expect(run.skipped).toHaveBeenCalledOnce();
  });

  it.each([
    [{ name: "test_tag[0]", passed: true }, "passed"],
    [{ name: "test_tag", passed: false, skipped: true }, "skipped"],
    [{ name: "test_tag_other", passed: true }, "errored"],
  ] as const)("checks the exact case result for %o", async (test, outcome) => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(null, JSON.stringify({ results: [{ tests: [test] }] }), "");
    });
    await start([...items.values()].slice(0, 1));
    expect(run[outcome]).toHaveBeenCalledOnce();
  });

  it("aborts the active process on cancellation and drops its result", async () => {
    execute.mockImplementationOnce((_cmd, _args, opts, done) => {
      const cancel = mocks.run.token.onCancellationRequested.mock.calls.at(-1)?.[0];
      cancel?.(undefined);
      expect(opts.signal.aborted).toBe(true);
      done(null, ok, "");
    });
    await start();
    expect(execute).toHaveBeenCalledOnce();
    expect(run.skipped).toHaveBeenCalledTimes(2);
    expect(run.passed).not.toHaveBeenCalled();
  });

  it("stops the queue when cancelled", async () => {
    run.token.isCancellationRequested = true;
    await start();
    expect(execute).not.toHaveBeenCalled();
    expect(run.end).toHaveBeenCalledOnce();
  });

  it("removes test items when a document leaves the starlark language mode", () => {
    expect(items.size).toBe(2);
    const originalLang = document.languageId;
    document.languageId = "plaintext";
    mocks.open.mock.calls[0]?.[0](document);
    document.languageId = originalLang;
    expect(items.size).toBe(0);
  });

  it("surfaces setup_error when no tests ran", async () => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({ results: [{ ["setup_error"]: "fixture boom", tests: [] }] }),
        ""
      );
    });
    await start([...items.values()].slice(0, 1));
    expect(run.errored).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ message: "setup failed: fixture boom" })
    );
    expect(run.passed).not.toHaveBeenCalled();
  });

  it("surfaces teardown_error after a passing test", async () => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 1 },
        JSON.stringify({
          results: [
            { ["teardown_error"]: "cleanup failed", tests: [{ name: "test_tag", passed: true }] },
          ],
        }),
        ""
      );
    });
    await start([...items.values()].slice(0, 1));
    expect(run.errored).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ message: "teardown failed: cleanup failed" })
    );
    expect(run.passed).not.toHaveBeenCalled();
  });

  it("surfaces synthetic load file errors without blaming the skytest version", async () => {
    execute.mockImplementationOnce((_cmd, _args, _opts, done) => {
      done(
        { code: 2 },
        JSON.stringify({
          results: [
            { tests: [{ name: "load file", passed: false, error: "undefined: provider" }] },
          ],
        }),
        ""
      );
    });
    await start([...items.values()].slice(0, 1));
    expect(run.errored).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ message: "undefined: provider" })
    );
  });
});
