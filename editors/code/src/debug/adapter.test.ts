import { describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { registerDebugger } from "./adapter";

const showErrorMessage = vi.hoisted(() => vi.fn());
const register = vi.hoisted(() =>
  vi.fn<(_type: string, provider: vscode.DebugConfigurationProvider) => void>()
);
vi.mock("./codelens", () => ({ registerTestCodeLens: vi.fn() }));
vi.mock("./testDebug", () => ({ isExpiredTestLaunch: vi.fn() }));
vi.mock("vscode", () => ({
  ["Disposable"]: vi.fn(),
  window: { showErrorMessage },
  debug: {
    registerDebugConfigurationProvider: register,
    registerDebugAdapterDescriptorFactory: vi.fn(),
    registerDebugAdapterTrackerFactory: vi.fn(),
  },
  languages: { registerEvaluatableExpressionProvider: vi.fn() },
}));

describe("guard validation before VS Code selects a debug server", () => {
  const config = { type: "sky-starlark", name: "Buck2", request: "attach", backend: "buck2" };
  function resolve(settings: Record<string, unknown>): unknown {
    register.mockClear();
    showErrorMessage.mockClear();
    registerDebugger({
      registerDisposable: vi.fn(),
      registerCommand: vi.fn(),
    } as unknown as ExtensionContext);
    const provider = register.mock.calls[0]?.[1];
    return provider?.resolveDebugConfigurationWithSubstitutedVariables?.(undefined, {
      ...config,
      ...settings,
    });
  }

  it("rejects both forms of guarded TCP attach after variable substitution", () => {
    for (const setting of ["debugServer", "port"]) {
      expect(resolve({ [setting]: 4711, guardLogpoints: true })).toBeNull();
      expect(showErrorMessage).toHaveBeenCalledWith(expect.stringContaining(setting));
    }
  });
  it("rejects malformed guard settings", () => {
    expect(resolve({ guardLogpoints: "false" })).toBeNull();
    expect(showErrorMessage).toHaveBeenCalledWith(expect.stringContaining("true or false"));
  });
  it("leaves unguarded debug servers and guarded local sessions alone", () => {
    for (const settings of [
      { debugServer: 4711 },
      { port: 4711, guardLogpoints: false },
      { guardLogpoints: true },
    ]) {
      expect(resolve(settings)).toEqual({ ...config, ...settings });
      expect(showErrorMessage).not.toHaveBeenCalled();
    }
  });
});
