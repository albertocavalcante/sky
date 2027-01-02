import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";

const mock = vi.hoisted(() => ({
  trusted: true,
  remoteName: undefined as string | undefined,
  starts: [] as ((s: vscode.DebugSession) => void)[],
  ends: [] as ((s: vscode.DebugSession) => void)[],
  factories: [] as vscode.DebugAdapterTrackerFactory[],
  start: vi.fn(),
  stop: vi.fn(),
}));
vi.mock("vscode", () => {
  function register<T>(list: T[], value: T): { dispose: () => void } {
    list.push(value);
    return {
      dispose: (): void => {
        const i = list.indexOf(value);
        if (i >= 0) {
          list.splice(i, 1);
        }
      },
    };
  }
  return {
    env: {
      get remoteName(): string | undefined {
        return mock.remoteName;
      },
    },
    workspace: {
      get isTrusted(): boolean {
        return mock.trusted;
      },
      getWorkspaceFolder: (): { uri: { fsPath: string; scheme: string } } => ({
        uri: { scheme: "file", fsPath: "/workspace" },
      }),
    },
    debug: {
      onDidStartDebugSession: (fn: (s: vscode.DebugSession) => void): { dispose: () => void } =>
        register(mock.starts, fn),
      onDidTerminateDebugSession: (fn: (s: vscode.DebugSession) => void): { dispose: () => void } =>
        register(mock.ends, fn),
      registerDebugAdapterTrackerFactory: (
        _type: string,
        factory: vscode.DebugAdapterTrackerFactory
      ): { dispose: () => void } => register(mock.factories, factory),
      startDebugging: mock.start,
      stopDebugging: mock.stop,
    },
  };
});
import { canDebugTest, checkFixtureTrust, debugTest, isExpiredTestLaunch } from "./testDebug";
const uri = { fsPath: "/workspace/test.star" } as unknown as vscode.Uri;
const run = {} as vscode.TestRun;
function session(config: vscode.DebugConfiguration): vscode.DebugSession {
  return { type: "sky-starlark", configuration: config, id: "session" } as vscode.DebugSession;
}
function tracker(s: vscode.DebugSession): vscode.DebugAdapterTracker {
  const result = mock.factories[0]?.createDebugAdapterTracker(s);
  if (result === undefined || result === null || "then" in result) {
    throw new Error("missing tracker");
  }
  return result;
}
function assertClean(): void {
  expect(mock.starts).toHaveLength(0);
  expect(mock.ends).toHaveLength(0);
  expect(mock.factories).toHaveLength(0);
}
beforeEach(() => {
  mock.trusted = true;
  mock.remoteName = undefined;
  mock.starts.length = 0;
  mock.ends.length = 0;
  mock.factories.length = 0;
  mock.start.mockReset().mockResolvedValue(true);
  mock.stop.mockReset().mockResolvedValue(undefined);
});
describe("debugTest", () => {
  it("checks trust before allowing fixture execution in a manual launch", () => {
    mock.trusted = false;
    expect(() => {
      checkFixtureTrust(true);
    }).toThrow("Trust");
    expect(() => {
      checkFixtureTrust(false);
    }).not.toThrow();
    expect(() => {
      checkFixtureTrust(undefined);
    }).not.toThrow();
    mock.trusted = true;
    expect(() => {
      checkFixtureTrust(true);
    }).not.toThrow();
  });

  it("allows a custom prefix only where skydap reads the project config", () => {
    expect(canDebugTest(uri, "check_a")).toBe(true);
    mock.remoteName = "ssh-remote";
    expect(canDebugTest(uri, "check_a")).toBe(false);
    expect(canDebugTest(uri, "test_a")).toBe(true);
  });

  it.each([0, 1])("returns DAP exit code %i and ignores other sessions", async (code) => {
    const result = debugTest(uri, "test_a", new AbortController().signal, run);
    const [, config, options] = mock.start.mock.calls[0] as [
      unknown,
      vscode.DebugConfiguration,
      unknown,
    ];
    expect(config).toMatchObject({
      mode: "test",
      program: uri.fsPath,
      testName: "test_a",
      useTestConfig: true,
    });
    expect(config).not.toHaveProperty("useTestFixtures");
    expect(isExpiredTestLaunch(config)).toBe(false);
    expect(options).toEqual({ testRun: run, suppressSaveBeforeStart: true });
    mock.ends[0]?.(session({ ...config, skyTestRunToken: "other" }));
    const t = tracker(session(config));
    t.onDidSendMessage?.({ type: "event", event: "exited", body: { exitCode: code } });
    t.onDidSendMessage?.({ type: "event", event: "terminated" });
    await expect(result).resolves.toBe(code);
    assertClean();
  });
  it("does not start a session in an untrusted workspace", async () => {
    mock.trusted = false;
    mock.start.mockResolvedValueOnce(false);
    await expect(debugTest(uri, "test_a", new AbortController().signal, run)).rejects.toThrow(
      "Trust"
    );
    expect(mock.start).not.toHaveBeenCalled();
    assertClean();
  });
  it("skips automatic config discovery on remote hosts", async () => {
    mock.remoteName = "ssh-remote";
    mock.start.mockResolvedValueOnce(false);
    await expect(debugTest(uri, "test_a", new AbortController().signal, run)).rejects.toThrow(
      "Could not start"
    );
    expect(mock.start.mock.calls[0]?.[1]).not.toHaveProperty("useTestConfig");
    assertClean();
  });
  it("rejects termination without an exit code", async () => {
    const result = debugTest(uri, "test_a", new AbortController().signal, run);
    const config = mock.start.mock.calls[0]?.[1] as vscode.DebugConfiguration;
    mock.ends[0]?.(session(config));
    await expect(result).rejects.toThrow("without an exit code");
    assertClean();
  });
  it("does not launch when already cancelled", async () => {
    const controller = new AbortController();
    controller.abort();
    await expect(debugTest(uri, "test_a", controller.signal, run)).rejects.toThrow("cancelled");
    expect(mock.start).not.toHaveBeenCalled();
    assertClean();
  });
  it("stops only the matching session when cancellation precedes delayed start", async () => {
    let started!: (v: boolean) => void;
    mock.start.mockReturnValue(
      new Promise<boolean>((resolve) => {
        started = resolve;
      })
    );
    const controller = new AbortController();
    const result = debugTest(uri, "test_a", controller.signal, run);
    const config = mock.start.mock.calls[0]?.[1] as vscode.DebugConfiguration;
    controller.abort();
    await expect(result).rejects.toThrow("cancelled");
    const own = session(config);
    mock.starts[0]?.(session({ ...config, skyTestRunToken: "other" }));
    expect(mock.stop).not.toHaveBeenCalled();
    mock.starts[0]?.(own);
    expect(mock.stop).toHaveBeenCalledWith(own);
    started(true);
    assertClean();
  });
  it("releases cancelled launches even if VS Code never settles startDebugging", async () => {
    vi.useFakeTimers();
    try {
      mock.start.mockReturnValueOnce(new Promise<boolean>(() => undefined));
      const controller = new AbortController();
      const result = debugTest(uri, "test_a", controller.signal, run);
      controller.abort();
      await expect(result).rejects.toThrow("cancelled");
      const config = mock.start.mock.calls[0]?.[1] as vscode.DebugConfiguration;
      expect(isExpiredTestLaunch(config)).toBe(true);
      await vi.advanceTimersByTimeAsync(10001);
      assertClean();
      expect(isExpiredTestLaunch(config)).toBe(true);
      expect(isExpiredTestLaunch({ type: "sky-starlark", name: "Manual", request: "launch" })).toBe(
        false
      );
    } finally {
      vi.useRealTimers();
    }
  });
  it("bounds the wait for an unreported session after a successful launch", async () => {
    vi.useFakeTimers();
    try {
      const result = debugTest(uri, "test_a", new AbortController().signal, run);
      const check = expect(result).rejects.toThrow("matching test debug session");
      await vi.advanceTimersByTimeAsync(10001);
      await check;
      assertClean();
    } finally {
      vi.useRealTimers();
    }
  });
  it("cleans up when cancellation races a successful launch with no session", async () => {
    vi.useFakeTimers();
    try {
      const controller = new AbortController();
      const result = debugTest(uri, "test_a", controller.signal, run);
      controller.abort();
      await expect(result).rejects.toThrow("cancelled");
      await vi.advanceTimersByTimeAsync(10001);
      expect(mock.stop).not.toHaveBeenCalled();
      assertClean();
    } finally {
      vi.useRealTimers();
    }
  });
  it("does not mistake a user-terminated test for a completed test", async () => {
    const result = debugTest(uri, "test_a", new AbortController().signal, run);
    const config = mock.start.mock.calls[0]?.[1] as vscode.DebugConfiguration;
    tracker(session(config)).onWillReceiveMessage?.({ type: "request", command: "terminate" });
    await expect(result).rejects.toThrow("stopped before the test completed");
    assertClean();
  });
  it("rejects launch and adapter failures", async () => {
    mock.start.mockResolvedValueOnce(false);
    await expect(debugTest(uri, "test_a", new AbortController().signal, run)).rejects.toThrow(
      "Could not start"
    );
    assertClean();
    const result = debugTest(uri, "test_a", new AbortController().signal, run);
    const config = mock.start.mock.calls[1]?.[1] as vscode.DebugConfiguration;
    tracker(session(config)).onError?.(new Error("broken"));
    await expect(result).rejects.toThrow("broken");
    assertClean();
  });
});
