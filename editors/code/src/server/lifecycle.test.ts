import { chmodSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { homedir, tmpdir } from "node:os";
import { join } from "node:path";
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
    version: "1.85.0",
    ["Disposable"]: Disposable,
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
      getConfiguration: () => ({
        get: (key: string): unknown => (key === "server.path" ? ui.path : undefined),
      }),
      textDocuments: [],
      notebookDocuments: [],
      workspaceFolders: undefined,
    }),
  });
}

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
  private readonly directory = realpathSync(mkdtempSync(join(tmpdir(), "sky-server-")));

  constructor() {
    this.ui = { path: join(this.directory, "skyls"), text: "", errors: [], log: [] };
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
      {} as vscode.ExtensionContext,
      createOutputChannel(this.ui) as vscode.LogOutputChannel
    );
  }

  /** Install a server that behaves as each mode in turn, then repeats the last. */
  install(...modes: Mode[]): void {
    writeFileSync(
      this.ui.path,
      `#!${process.execPath}\nconst MODES = ${JSON.stringify(modes)};\n${SERVER}`
    );
    chmodSync(this.ui.path, 0o755);
  }

  async restart(timeoutMs?: number): Promise<void> {
    return this.bundle.restartLanguageServer(this.ctx, timeoutMs);
  }

  runs(): { pid: number; cwd: string }[] {
    let text = "";
    try {
      text = readFileSync(join(this.directory, "runs"), "utf-8");
    } catch {
      // Never started.
    }
    return text
      .split("\n")
      .filter((line) => line !== "")
      .map((line) => ({ pid: parseInt(line, 10), cwd: line.slice(line.indexOf(" ") + 1) }));
  }

  alive(): boolean[] {
    return this.runs().map(({ pid }) => isAlive(pid));
  }

  async waitForRuns(count: number): Promise<void> {
    await vi.waitFor(
      () => {
        expect(this.runs()).toHaveLength(count);
      },
      { timeout: 5_000 }
    );
  }

  crash(): void {
    const pid = this.runs().at(-1)?.pid;
    if (pid !== undefined) {
      process.kill(pid, "SIGKILL");
    }
  }

  async cleanUp(): Promise<void> {
    await this.ctx.dispose();
    for (const { pid } of this.runs()) {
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
const DEADLINE_MS = 1_500;

const options = { concurrent: true, timeout: 20_000 };

// Windows cannot run the fake server's `#!` line.
describe.skipIf(process.platform === "win32")("server process", options, () => {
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

  it(
    "starts outside the workspace, restarts and stops a working server",
    withHarness(async (h) => {
      h.install("good");
      await h.restart();
      expect(h.ui.text).toContain("$(check)");
      expect(h.runs()[0]?.cwd).toBe(realpathSync(homedir()));
      await h.restart();
      expect(h.alive()).toEqual([false, true]);
      await h.ctx.dispose();
      expect(h.alive()).toEqual([false, false]);
      expect(h.ui.errors).toEqual([]);
      expect(h.ui.log.join("\n")).not.toMatch(/did not shut down cleanly|process ended/u);
    })
  );

  it.each<Mode>(["silent", "stubborn"])(
    "kills a %s server at the deadline",
    withHarness(async (h, mode: Mode) => {
      h.install(mode, "good");
      await h.restart(DEADLINE_MS);
      expect(h.alive()).toEqual([false]);
      expect(h.ui.text).toContain("$(error)");
      expect(h.ui.errors).toEqual([
        expect.stringContaining("did not answer within 1.5 seconds and was stopped"),
      ]);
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
      await first;
      expect(h.alive()[0]).toBe(false);
      await h.waitForRuns(2);
      await h.ctx.dispose();
      await second;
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
        expect.stringContaining(
          mode === "exit" ? "skyls stopped before it was ready (exit code 3)" : "no thanks"
        ),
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
      expect(h.ui.errors).toEqual([expect.stringContaining("ENOENT")]);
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
    })
  );

  it.each<Mode>(["stubborn", "exit", "refuse"])(
    "stops a crash restart that fails: %s",
    withHarness(async (h, mode: Mode) => {
      h.install("good", mode, "good");
      await h.restart(DEADLINE_MS);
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
      h.bundle.activate({ subscriptions: [] } as unknown as vscode.ExtensionContext);
      await h.waitForRuns(1);
      await h.bundle.deactivate();
      expect(h.alive()).toEqual([false]);
    })
  );
});
