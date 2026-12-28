import { describe, expect, it, vi } from "vitest";
import type { ExtensionContext } from "../context";
import { registerTestCodeLens } from "./codelens";

const mocks = vi.hoisted(() => ({ executeTask: vi.fn() }));

vi.mock("vscode", () => ({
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
    getWorkspaceFolder: (): undefined => undefined,
    getConfiguration: (): { get: () => string } => ({ get: (): string => "" }),
    textDocuments: [],
  },
  window: {},
  languages: { registerCodeLensProvider: (): object => ({}) },
  ["ProcessExecution"]: class ProcessExecution {
    constructor(
      public process: string,
      public args: string[]
    ) {}
  },
  ["Task"]: class Task {
    constructor(
      public definition: unknown,
      public scope: unknown,
      public name: string,
      public source: string,
      public execution: unknown
    ) {}
  },
  ["TaskScope"]: { ["Workspace"]: 2 },
  tasks: { executeTask: mocks.executeTask },
}));

import * as vscode from "vscode";

describe("Run Test command", () => {
  it.each([
    ["test_value", ["/workspace with spaces/a_test.star::test_value"]],
    ["test_value_more", ["/workspace with spaces/a_test.star::test_value_more"]],
    [undefined, ["/workspace with spaces/a_test.star"]],
  ])("passes a single exact selector for %s", async (name, expected) => {
    const commands = new Map<string, (...args: unknown[]) => Promise<void>>();
    const ctx = {
      registerDisposable: vi.fn(),
      registerCommand: (key: string, command: (...args: unknown[]) => Promise<void>): void => {
        commands.set(key, command);
      },
    } as unknown as ExtensionContext;
    registerTestCodeLens(ctx);
    mocks.executeTask.mockClear();
    const command = commands.get("sky-starlark.runTest");
    expect(command).toBeDefined();
    await command?.(vscode.Uri.file("/workspace with spaces/a_test.star"), name);
    expect(mocks.executeTask).toHaveBeenCalledOnce();
    expect(mocks.executeTask).toHaveBeenCalledWith(
      expect.objectContaining({
        execution: expect.objectContaining({ process: "skytest", args: expected }),
      })
    );
  });
});
