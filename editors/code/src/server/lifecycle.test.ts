import { chmodSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { homedir, tmpdir } from "node:os";
import { dirname, join } from "node:path";
import type { LanguageServer } from "basevsc/server";
import { build } from "esbuild";
import { beforeAll, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import type * as context from "../context";
import type * as extension from "../extension";
import type * as client from "./client";

/*
 * Runs the bundled extension with the real vscode-languageclient against real
 * child processes. Only the `vscode` module is replaced.
 */

type Bundle = typeof context & typeof extension & typeof client;

/** Stands in for any part of the VS Code API whose behavior does not matter here. */
function anything(overrides: Record<string, unknown> = {}): object {
  return new Proxy(
    function () {
      // Callable and constructible.
    },
    {
      get: (target, key): unknown => {
        if (typeof key === "string" && key in overrides) {
          return overrides[key];
        }
        if (key === "prototype") {
          return target.prototype as unknown;
        }
        if (key === "then" || typeof key === "symbol") {
          return undefined;
        }
        return anything();
      },
      apply: () => anything(),
    }
  );
}

class EventEmitter<T> {
  private readonly listeners = new Set<(event: T) => void>();
  readonly event = (listener: (event: T) => void): { dispose: () => void } => {
    this.listeners.add(listener);
    return { dispose: (): boolean => this.listeners.delete(listener) };
  };
  fire(event: T): void {
    for (const listener of [...this.listeners]) {
      listener(event);
    }
  }
  dispose(): void {
    this.listeners.clear();
  }
}

interface Ui {
  path: string;
  text: string;
  errors: string[];
  log: string[];
  trusted: boolean;
  folders: { uri: { toString: () => string }; name: string; index: number }[];
  folderChanges: EventEmitter<unknown>;
}

class Disposable {
  constructor(readonly dispose: () => void) {}
}

function createOutputChannel(ui: Ui): object {
  const log = (message: unknown): void => {
    ui.log.push(String(message));
  };
  return anything({ info: log, warn: log, error: log, append: log, appendLine: log });
}

function createVscode(ui: Ui): object {
  return anything({
    version: "1.107.0",
    ["Disposable"]: Disposable,
    ["CancellationTokenSource"]: class {
      readonly token = { isCancellationRequested: false };
      cancel(): void {
        this.token.isCancellationRequested = true;
      }
      dispose = vi.fn();
    },
    ["EventEmitter"]: EventEmitter,
    window: anything({
      createOutputChannel: () => createOutputChannel(ui),
      createStatusBarItem: () => ({
        set text(value: string) {
          ui.text = value;
        },
        show: (): void => undefined,
        dispose: (): void => undefined,
      }),
      showErrorMessage: async (message: string): Promise<undefined> => {
        ui.errors.push(message);
        return Promise.resolve(undefined);
      },
      visibleTextEditors: [],
      tabGroups: anything({ all: [] }),
    }),
    workspace: anything({
      get isTrusted() {
        return ui.trusted;
      },
      get workspaceFolders() {
        return ui.folders;
      },
      onDidChangeWorkspaceFolders: ui.folderChanges.event,
      getConfiguration: () => ({
        get: (key: string): unknown => (key === "server.path" ? ui.path : undefined),
      }),
      textDocuments: [],
      notebookDocuments: [],
    }),
  });
}

/** A shell script that starts the server and waits for it, instead of using `exec`. */
const WRAPPER = `#!/bin/sh
echo "$$ $PWD" >> "$(dirname "$0")/wrappers"
"$(dirname "$0")/skyls" "$@"
exit $?
`;

/** A server in the shape of skyls: LSP over stdio, and no `--stdio` flag. */
const SERVER = `
const fs = require("node:fs");
if (process.argv.length > 2) process.exit(2);
fs.appendFileSync(__dirname + "/runs", process.pid + " " + process.cwd() + "\\n");
const run = fs.readFileSync(__dirname + "/runs", "utf-8").trim().split("\\n").length;
const mode = MODES[Math.min(run, MODES.length) - 1];
if (mode === "exit") process.exit(3);
if (mode === "stubborn" || mode === "wedged") {
  process.on("SIGTERM", () => {});
  setInterval(() => {}, 1000);
}
if (mode === "silent") setInterval(() => {}, 1000);
let input = "";
process.stdin.on("data", (data) => {
  input += data;
  for (;;) {
    const header = /Content-Length: (\\d+)\\r\\n\\r\\n/.exec(input);
    if (!header) return;
    const start = header.index + header[0].length;
    if (input.length < start + Number(header[1])) return;
    const message = JSON.parse(input.slice(start, start + Number(header[1])));
    input = input.slice(start + Number(header[1]));
    if (mode === "silent" || mode === "stubborn") continue;
    if (mode === "wedged" && message.method !== "initialize") continue;
    if (message.method === "exit") process.exit(0);
    if (message.method === "initialize") fs.appendFileSync(__dirname + "/roots", JSON.stringify(message.params.workspaceFolders) + "\\n");
    if (message.id === undefined) continue;
    const reply = { jsonrpc: "2.0", id: message.id };
    if (mode === "refuse") reply.error = { code: -32603, message: "no thanks" };
    else reply.result = message.method === "initialize" ? { capabilities: { hoverProvider: true, semanticTokensProvider: {
      legend: { tokenTypes: [], tokenModifiers: [] }, full: true } } } : null;
    const body = JSON.stringify(reply);
    process.stdout.write("Content-Length: " + body.length + "\\r\\n\\r\\n" + body);
  }
});
`;

type Mode = "good" | "silent" | "stubborn" | "wedged" | "exit" | "refuse";

function isAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

let code = "";

/** One extension instance with its own server executable. */
class Harness {
  readonly ui: Ui;
  readonly ctx: context.ExtensionContext;
  readonly bundle: Bundle;
  private readonly server: LanguageServer;
  private timeoutSeconds = 30;
  private readonly directory = realpathSync(mkdtempSync(join(tmpdir(), "sky-server-")));

  constructor() {
    this.ui = {
      path: join(this.directory, "skyls"),
      text: "",
      errors: [],
      log: [],
      trusted: true,
      folders: [],
      folderChanges: new EventEmitter(),
    };
    const vscodeStub = createVscode(this.ui);
    const nodeRequire = createRequire(__filename);
    const module = { exports: {} };
    // eslint-disable-next-line @typescript-eslint/no-implied-eval
    const evaluate = new Function("require", "module", "exports", code);
    evaluate(
      (id: string) => (id === "vscode" ? Object.create(vscodeStub) : nodeRequire(id)) as unknown,
      module,
      module.exports
    );
    this.bundle = module.exports as Bundle;
    this.ctx = new this.bundle.ExtensionContext(
      this.extensionContext(),
      createOutputChannel(this.ui) as vscode.LogOutputChannel
    );
    this.server = this.bundle.createServer(this.ctx, () => this.timeoutSeconds);
  }

  extensionContext(): vscode.ExtensionContext {
    return {
      subscriptions: [],
      globalStorageUri: { fsPath: join(this.directory, "storage") },
    } as unknown as vscode.ExtensionContext;
  }

  /** Put a wrapper script in front of the installed server. */
  wrap(): void {
    this.ui.path = join(this.directory, "wrapper");
    writeFileSync(this.ui.path, WRAPPER);
    chmodSync(this.ui.path, 0o755);
  }

  /** Install a server that behaves as each mode in turn, then repeats the last. */
  install(...modes: Mode[]): void {
    writeFileSync(
      this.ui.path,
      `#!${process.execPath}\nconst MODES = ${JSON.stringify(modes)};\n${SERVER}`
    );
    chmodSync(this.ui.path, 0o755);
  }

  async restart(timeoutSeconds = 30): Promise<void> {
    this.timeoutSeconds = timeoutSeconds;
    await this.server.restart();
  }

  async dispose(): Promise<void> {
    await this.server.dispose();
    this.ctx.dispose();
  }

  runs(file: "runs" | "wrappers" = "runs"): { pid: number; cwd: string }[] {
    let text = "";
    try {
      text = readFileSync(join(this.directory, file), "utf-8");
    } catch {
      // Never started.
    }
    return text
      .split("\n")
      .filter((line) => line !== "")
      .map((line) => ({ pid: parseInt(line, 10), cwd: line.slice(line.indexOf(" ") + 1) }));
  }

  alive(file: "runs" | "wrappers" = "runs"): boolean[] {
    return this.runs(file).map(({ pid }) => isAlive(pid));
  }

  async waitForRuns(count: number): Promise<void> {
    await vi.waitFor(
      () => {
        expect(this.runs()).toHaveLength(count);
      },
      { timeout: 5_000 }
    );
  }

  async waitForRoots(expected: unknown): Promise<void> {
    await vi.waitFor(
      () => {
        const records = readFileSync(join(this.directory, "roots"), "utf8").trim().split("\n");
        expect(JSON.parse(records.at(-1) ?? "null")).toEqual(expected);
      },
      { timeout: 5000 }
    );
  }

  crash(): void {
    const pid = this.runs().at(-1)?.pid;
    if (pid !== undefined) {
      process.kill(pid, "SIGKILL");
    }
  }

  async cleanUp(): Promise<void> {
    await this.dispose();
    for (const { pid } of [...this.runs(), ...this.runs("wrappers")]) {
      if (isAlive(pid)) {
        process.kill(pid, "SIGKILL");
      }
    }
    rmSync(this.directory, { recursive: true, force: true });
  }
}

const withHarness =
  <Args extends unknown[]>(test: (harness: Harness, ...args: Args) => Promise<void>) =>
  async (...args: Args): Promise<void> => {
    const harness = new Harness();
    try {
      await test(harness, ...args);
    } finally {
      await harness.cleanUp();
    }
  };

/** Long enough for a working fake server to start on a busy machine. */
const DEADLINE_SECONDS = 1.5;

const options = { concurrent: true, timeout: 20_000 };

beforeAll(async () => {
  const result = await build({
    stdin: {
      contents: `
        export * from "./src/context";
        export * from "./src/extension";
        export * from "./src/server/client";
      `,
      resolveDir: process.cwd(),
    },
    bundle: true,
    write: false,
    external: ["vscode"],
    format: "cjs",
    platform: "node",
  });
  code = result.outputFiles[0]?.text ?? "";
});

// Windows cannot run the fake server's `#!` line.
describe.skipIf(process.platform === "win32")("server process", options, () => {
  it(
    "starts outside the workspace, restarts and stops a working server",
    withHarness(async (h) => {
      h.install("good");
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
      expect(h.runs()[0]?.cwd).toBe(realpathSync(homedir()));
      await h.restart();
      expect(h.alive()).toEqual([false, true]);
      await h.dispose();
      expect(h.alive()).toEqual([false, false]);
      expect(h.ui.errors).toEqual([]);
      expect(h.ui.log.join("\n")).not.toMatch(/did not shut down cleanly|process ended/u);
    })
  );

  it(
    "uses the latest roots after changes during startup, removal and disposal",
    withHarness(async (h) => {
      h.install("silent", "good");
      const first = h.restart();
      await h.waitForRuns(1);
      const a = {
        uri: { scheme: "file", fsPath: "/a", toString: (): string => "file:///a" },
        name: "a",
        index: 0,
      };
      const b = {
        uri: { scheme: "file", fsPath: "/b", toString: (): string => "file:///b" },
        name: "b",
        index: 1,
      };
      h.ui.folders = [a];
      h.ui.folderChanges.fire({ added: [a], removed: [] });
      h.ui.folders = [a, b];
      h.ui.folderChanges.fire({ added: [b], removed: [] });
      await first;
      await h.waitForRoots([
        { uri: "file:///a", name: "a" },
        { uri: "file:///b", name: "b" },
      ]);
      h.ui.folders = [b];
      h.ui.folderChanges.fire({ added: [], removed: [a] });
      await h.waitForRoots([{ uri: "file:///b", name: "b" }]);
      const count = h.runs().length;
      const stopping = h.dispose();
      h.ui.folderChanges.fire({ added: [a], removed: [] });
      await stopping;
      h.ui.folderChanges.fire({ added: [a], removed: [] });
      expect(h.runs()).toHaveLength(count);
      expect(h.alive().every((alive) => !alive)).toBe(true);
    })
  );

  it.each<Mode>(["silent", "stubborn"])(
    "kills a %s server at the deadline",
    withHarness(async (h, mode: Mode) => {
      h.install(mode, "good");
      await h.restart(DEADLINE_SECONDS);
      expect(h.alive()).toEqual([false]);
      expect(h.ui.text).toContain("$(error)");
      expect(h.ui.errors).toEqual([expect.stringContaining("did not start within 1.5 seconds")]);
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
    })
  );

  it.each<Mode>(["silent", "stubborn"])(
    "cancels the start of a %s server",
    withHarness(async (h, mode: Mode) => {
      h.install(mode);
      const first = h.restart();
      await h.waitForRuns(1);
      const second = h.restart();
      await h.waitForRuns(2);
      expect(h.alive()[0]).toBe(false);
      await h.dispose();
      await Promise.all([first, second]);
      expect(h.alive()).toEqual([false, false]);
      expect(h.ui.errors).toEqual([]);
    })
  );

  it.each<Mode>(["exit", "refuse"])(
    "recovers from a server that fails: %s",
    withHarness(async (h, mode: Mode) => {
      h.install(mode, "good");
      await h.restart();
      expect(h.ui.text).toContain("$(error)");
      expect(h.ui.errors).toEqual([
        expect.stringContaining(mode === "exit" ? "exited with code 3" : "no thanks"),
      ]);
      expect(h.alive()).toEqual([false]);
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
    })
  );

  it(
    "reports a missing executable once",
    withHarness(async (h) => {
      await h.restart();
      expect(h.ui.text).toContain("$(error)");
      expect(h.ui.errors).toEqual([expect.stringContaining(`not found: ${h.ui.path}`)]);
    })
  );

  it(
    "reports a file that is not a program once",
    withHarness(async (h) => {
      h.install("good");
      h.ui.path = join(h.ui.path, "skyls");
      await h.restart();
      expect(h.ui.errors).toEqual([expect.stringContaining("ENOTDIR")]);
    })
  );

  it(
    "replaces a server that stopped answering",
    withHarness(async (h) => {
      h.install("wedged", "good");
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
      expect(h.alive()).toEqual([false, true]);
    })
  );

  it(
    "restarts a crashed server",
    withHarness(async (h) => {
      h.install("good");
      await h.restart();
      h.crash();
      await h.waitForRuns(2);
      await vi.waitFor(() => {
        expect(h.ui.text).toContain("$(check)");
      });
      expect(h.ui.errors).toEqual([]);
      expect(h.ui.log.join("\n")).toContain("was ended by SIGKILL");
    })
  );

  it(
    "stops a crash restart that never answers",
    withHarness(async (h) => {
      h.install("good", "stubborn", "good");
      await h.restart(DEADLINE_SECONDS);
      h.crash();
      await h.waitForRuns(2);
      await vi.waitFor(
        () => {
          expect(h.alive()).toEqual([false, false]);
          expect(h.ui.text).toContain("$(error)");
        },
        { timeout: 5_000 }
      );
      expect(h.ui.errors).toHaveLength(1);
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
    })
  );

  it.each<Mode>(["exit", "refuse"])(
    "tries again when a crash restart fails: %s",
    withHarness(async (h, mode: Mode) => {
      h.install("good", mode, "good");
      await h.restart();
      h.crash();
      await h.waitForRuns(3);
      await vi.waitFor(() => {
        expect(h.ui.text).toContain("$(check)");
      });
      expect(h.alive()).toEqual([false, false, true]);
      expect(h.ui.errors).toEqual([]);
    })
  );

  it(
    "gives up on a server that keeps failing after a crash",
    withHarness(async (h) => {
      h.install("good", "exit");
      await h.restart();
      h.crash();
      await vi.waitFor(
        () => {
          expect(h.ui.text).toContain("$(error)");
        },
        { timeout: 5_000 }
      );
      expect(h.runs()).toHaveLength(5);
      expect(h.ui.errors).toHaveLength(1);
    })
  );

  it.each<Mode>(["good", "stubborn"])(
    "stops a %s server behind a wrapper script",
    withHarness(async (h, mode: Mode) => {
      h.install(mode);
      h.wrap();
      const start = h.restart();
      await h.waitForRuns(1);
      if (mode === "good") {
        await start;
        expect(h.ui.text).toContain("$(check)");
      }
      await h.dispose();
      expect(h.alive("wrappers")).toEqual([false]);
      await vi.waitFor(() => {
        expect(h.alive()).toEqual([false]);
      });
    })
  );

  it(
    "cancels a crash restart in progress",
    withHarness(async (h) => {
      h.install("good", "stubborn", "good");
      await h.restart();
      h.crash();
      await h.waitForRuns(2);
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
      expect(h.alive()).toEqual([false, false, true]);
      expect(h.ui.errors).toEqual([]);
    })
  );

  it(
    "does not hold activation, and stops the server on deactivation",
    withHarness(async (h) => {
      h.install("stubborn");
      h.bundle.activate(h.extensionContext());
      await h.waitForRuns(1);
      await h.bundle.deactivate();
      expect(h.alive()).toEqual([false]);
    })
  );
});

// Not concurrent: the other tests need the real PATH.
describe.skipIf(process.platform === "win32")("server lookup", () => {
  it(
    "runs skyls from PATH",
    withHarness(async (h) => {
      h.install("good");
      vi.stubEnv("PATH", dirname(h.ui.path));
      h.ui.path = "";
      try {
        await h.restart();
      } finally {
        vi.unstubAllEnvs();
      }
      expect(h.ui.text).toContain("$(check)");
      expect(h.alive()).toEqual([true]);
    })
  );

  it(
    "does not show a popup when skyls is not on PATH",
    withHarness(async (h) => {
      h.ui.path = "";
      vi.stubEnv("PATH", h.extensionContext().globalStorageUri.fsPath);
      try {
        await h.restart();
      } finally {
        vi.unstubAllEnvs();
      }
      expect(h.ui.text).toContain("$(error)");
      expect(h.ui.errors).toEqual([]);
      expect(h.ui.log.join("\n")).toContain("'skyls' was not found on PATH");
    })
  );
});
