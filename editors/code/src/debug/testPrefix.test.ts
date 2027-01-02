import { mkdirSync, mkdtempSync, realpathSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, sep } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { documentTests } from "./discovery";
import {
  onTestPrefixChange,
  recheckTestPrefixes,
  testPrefix,
  watchTestPrefixes,
} from "./testPrefix";

const mocks = vi.hoisted(() => ({ folders: [] as string[], folderChange: vi.fn() }));
vi.mock("vscode", () => ({
  ["Disposable"]: class {
    constructor(public dispose: () => void) {}
  },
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
    mkdirSync(join(root, "a"));
    mkdirSync(join(root, "b"));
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
    mkdirSync(join(root, "outside"));
    expect(prefixFor("outside/x_test.star")).toBe("root_");
    mkdirSync(join(root, "b/.git"));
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
    recheckTestPrefixes();
    expect(prefixFor("a/x_test.star")).toBe("test_");
  });

  it("follows SKY_CONFIG", () => {
    write("a/sky.toml", '[test]\nprefix = "check_"\n');
    write("a/other.toml", '[test]\nprefix = "other_"\n');
    vi.stubEnv("SKY_CONFIG", "other.toml");
    expect(prefixFor("a/x_test.star")).toBe("other_");
  });

  it.skipIf(process.platform === "win32")("searches from the real path, as skytest does", () => {
    write("real/sky.toml", '[test]\nprefix = "real_"\n');
    mkdirSync(join(root, "real/project"));
    symlinkSync(join(root, "real/project"), join(root, "link"));
    mocks.folders = [join(root, "link")];
    expect(prefixFor("link/x_test.star")).toBe("real_");
  });

  it("rescans an unchanged document only when an edit changes the prefix", () => {
    const file = uri(join(root, "a/x_test.star"));
    const document = {
      uri: file,
      version: 1,
      getText: () => "def helper():\n    pass\ndef test_old():\n    pass\ndef prüf_a(x):\n    pass",
    } as unknown as vscode.TextDocument;
    const names = (): string[] => documentTests(document).map(({ name }) => name);
    const watch = vi.fn<(listener: (changed: vscode.Uri) => void) => void>();
    const listener = vi.fn();
    const disposables: vscode.Disposable[] = [];
    const ctx = {
      registerDisposable: (item: vscode.Disposable) => disposables.push(item),
      fileWatcher: { onDidChange: watch, onDidCreate: watch },
      directoryDeleteWatcher: { onDidDelete: watch },
    } as unknown as ExtensionContext;
    onTestPrefixChange(ctx, listener);
    watchTestPrefixes(ctx);
    const [changed, created, deleted] = watch.mock.calls.map(([call]) => call);
    expect(names()).toEqual(["test_old"]);

    const config = write("a/sky.toml", '[test]\nprefix = "prüf_"\n');
    changed?.(file);
    expect(listener).not.toHaveBeenCalled();
    created?.(uri(config));
    expect(listener).toHaveBeenCalledOnce();
    expect(names()).toEqual(["prüf_a"]);
    write("a/sky.toml", '[lint]\n[test]\nprefix = "prüf_"\n');
    changed?.(uri(config));
    expect(listener).toHaveBeenCalledOnce();
    rmSync(config);
    deleted?.(uri(config));
    expect(names()).toEqual(["test_old"]);

    // Nothing reports an edit in a folder while it is outside the workspace.
    write("a/sky.toml", '[test]\nprefix = "prüf_"\n');
    mocks.folderChange.mock.calls.at(-1)?.[0]();
    expect(listener).toHaveBeenCalledTimes(3);
    expect(names()).toEqual(["prüf_a"]);
    disposables[0]?.dispose();
    mocks.folderChange.mock.calls.at(-1)?.[0]();
    expect(listener).toHaveBeenCalledTimes(3);
  });
});
