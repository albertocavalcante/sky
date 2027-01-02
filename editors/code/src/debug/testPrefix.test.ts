import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, sep } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { documentTests } from "./discovery";
import { forgetTestPrefixes, onTestPrefixChange, testPrefix } from "./testPrefix";

const mocks = vi.hoisted(() => ({ folders: [] as string[], folderChange: vi.fn() }));
vi.mock("vscode", () => ({
  workspace: {
    getWorkspaceFolder: (uri: { fsPath: string }): object | undefined => {
      const path = mocks.folders.find((folder) => uri.fsPath.startsWith(folder + sep));
      return path === undefined ? undefined : { uri: { fsPath: path } };
    },
    onDidChangeWorkspaceFolders: mocks.folderChange,
  },
}));

const uri = (fsPath: string): vscode.Uri => ({ fsPath }) as unknown as vscode.Uri;

describe("testPrefix", () => {
  let root: string;
  const write = (path: string, text: string): string => {
    const full = join(root, path);
    mkdirSync(dirname(full), { recursive: true });
    writeFileSync(full, text);
    return full;
  };
  const prefixFor = (path: string): string => testPrefix(uri(join(root, path)));

  beforeEach(() => {
    vi.stubEnv("SKY_CONFIG", "");
    root = realpathSync(mkdtempSync(join(tmpdir(), "sky-prefix-")));
    // Keeps the search away from config files above the temporary directory.
    mkdirSync(join(root, ".git"));
    mocks.folders = [join(root, "a"), join(root, "b")];
    forgetTestPrefixes();
  });
  afterEach(() => {
    vi.unstubAllEnvs();
    rmSync(root, { recursive: true, force: true });
  });

  it("keeps folders with different prefixes apart", () => {
    write("a/sky.toml", '[test]\nprefix = "check_"\n');
    write("b/sky.toml", '[test]\nprefix = "spec_"\n');
    expect(prefixFor("a/x_test.star")).toBe("check_");
    expect(prefixFor("b/deep/x_test.star")).toBe("spec_");
  });

  it("starts at the workspace folder, as a run does, and stops at the Git root", () => {
    write("sky.toml", '[test]\nprefix = "root_"\n');
    write("a/deep/sky.toml", '[test]\nprefix = "deep_"\n');
    expect(prefixFor("a/deep/x_test.star")).toBe("root_");
    expect(prefixFor("outside/x_test.star")).toBe("root_");
    mkdirSync(join(root, "b/.git"), { recursive: true });
    expect(prefixFor("b/x_test.star")).toBe("test_");
  });

  it.each([
    ["no test section", "[lint]\n"],
    ["an empty prefix", '[test]\nprefix = ""\n'],
    ["a prefix that is not a string", "[test]\nprefix = 1\n"],
    ["a test value that is not a table", 'test = "check_"\n'],
    ["invalid TOML", '[test\nprefix = "check_"\n'],
  ])("uses the default for %s", (_name, text) => {
    write("a/sky.toml", text);
    expect(prefixFor("a/x_test.star")).toBe("test_");
  });

  it("does not guess from a config that is code or from conflicting files", () => {
    write("a/config.sky", 'def configure():\n    return {"test": {"prefix": "check_"}}\n');
    expect(prefixFor("a/x_test.star")).toBe("test_");
    write("a/sky.toml", '[test]\nprefix = "check_"\n');
    forgetTestPrefixes();
    expect(prefixFor("a/x_test.star")).toBe("test_");
  });

  it("follows SKY_CONFIG", () => {
    write("a/sky.toml", '[test]\nprefix = "check_"\n');
    write("a/other.toml", '[test]\nprefix = "other_"\n');
    vi.stubEnv("SKY_CONFIG", "other.toml");
    expect(prefixFor("a/x_test.star")).toBe("other_");
  });

  it("rescans an unchanged document after a config edit and ignores other files", () => {
    const file = uri(join(root, "a/x_test.star"));
    const document = {
      uri: file,
      version: 1,
      getText: () =>
        "def helper():\n    pass\ndef test_old():\n    pass\ndef check_new(x):\n    pass",
    } as unknown as vscode.TextDocument;
    const names = (): string[] => documentTests(document).map(({ name }) => name);
    const watch = vi.fn<(listener: (changed: vscode.Uri) => void) => void>();
    const listener = vi.fn();
    onTestPrefixChange(
      {
        registerDisposable: vi.fn(),
        fileWatcher: { onDidChange: watch, onDidCreate: watch },
        directoryDeleteWatcher: { onDidDelete: watch },
      } as unknown as ExtensionContext,
      listener
    );
    expect(watch).toHaveBeenCalledTimes(3);
    expect(names()).toEqual(["test_old"]);

    const config = write("a/sky.toml", '[test]\nprefix = "check_"\n');
    watch.mock.calls[0]?.[0](file);
    expect(listener).not.toHaveBeenCalled();
    expect(names()).toEqual(["test_old"]);
    watch.mock.calls[1]?.[0](uri(config));
    expect(listener).toHaveBeenCalledOnce();
    expect(names()).toEqual(["check_new"]);
    rmSync(config);
    watch.mock.calls[2]?.[0](uri(config));
    expect(names()).toEqual(["test_old"]);
  });
});
