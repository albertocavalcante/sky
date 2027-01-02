import * as fs from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";

const mocks = vi.hoisted(() => ({
  findFiles: vi.fn(),
  readFile: vi.fn(),
  getWorkspaceFolder: vi.fn(),
  workspace: { isTrusted: true, workspaceFolders: [] as { uri: { scheme: string } }[] },
}));
vi.mock("vscode", () => ({
  ["RelativePattern"]: class {
    constructor(
      public base: unknown,
      public pattern: string
    ) {}
  },
  workspace: {
    get isTrusted(): boolean {
      return mocks.workspace.isTrusted;
    },
    get workspaceFolders(): typeof mocks.workspace.workspaceFolders {
      return mocks.workspace.workspaceFolders;
    },
    findFiles: mocks.findFiles,
    getWorkspaceFolder: mocks.getWorkspaceFolder,
    fs: { readFile: mocks.readFile },
  },
}));
import { findTestFiles, readTestFile, readTestText } from "./workspaceTests";
const uri = (path: string, scheme = "file"): vscode.Uri =>
  ({
    path,
    fsPath: path,
    scheme,
    toString: () => `${scheme}://${path}`,
  }) as unknown as vscode.Uri;
const token = { isCancellationRequested: false } as vscode.CancellationToken;

describe("workspace test discovery", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    mocks.workspace.isTrusted = true;
    mocks.workspace.workspaceFolders = [{ uri: { scheme: "file" } }, { uri: { scheme: "file" } }];
    mocks.getWorkspaceFolder.mockReturnValue({});
    mocks.readFile.mockResolvedValue(new TextEncoder().encode("def test_one():\r\n    pass\n"));
  });
  it("enumerates local roots lazily, excludes build trees, and deduplicates", async () => {
    const file = uri("/project/test_one.star");
    mocks.findFiles.mockResolvedValue([file]);
    expect(mocks.findFiles).not.toHaveBeenCalled();
    expect(await findTestFiles(token)).toEqual([file]);
    expect(mocks.findFiles).toHaveBeenCalledTimes(2);
    expect(mocks.findFiles.mock.calls[0]?.[1]).toContain("node_modules");
    expect(mocks.readFile).not.toHaveBeenCalled();
  });
  it("skips untrusted and remote roots and respects cancellation", async () => {
    mocks.workspace.isTrusted = false;
    expect(await findTestFiles(token)).toEqual([]);
    mocks.workspace.isTrusted = true;
    mocks.workspace.workspaceFolders = [{ uri: { scheme: "vscode-remote" } }];
    expect(await findTestFiles(token)).toEqual([]);
    expect(
      await findTestFiles({ isCancellationRequested: true } as vscode.CancellationToken)
    ).toEqual([]);
    expect(mocks.findFiles).not.toHaveBeenCalled();
  });
  it("rejects overflow instead of silently returning an incomplete index", async () => {
    mocks.findFiles.mockResolvedValue(
      Array.from({ length: 10_001 }, () => uri("/project/test_one.star"))
    );
    await expect(findTestFiles(token)).rejects.toThrow("Too many test files");
  });
  it("reads a single regular file, honors cancellation and rejects oversize or changing input", async () => {
    const root = await fs.mkdtemp(join(tmpdir(), "sky-read-"));
    try {
      const file = join(root, "test_one.star");
      await fs.writeFile(file, "def test_one():\r\n    pass\n");
      mocks.getWorkspaceFolder.mockReturnValue({ uri: uri(root) });
      expect(await readTestFile(uri(file), token)).toEqual({
        spans: [{ name: "test_one", line: 0, hasParams: false }],
        lineLengths: [15, 8, 0],
      });
      const aborted = { isCancellationRequested: false };
      const loading = readTestFile(uri(file), aborted as vscode.CancellationToken);
      aborted.isCancellationRequested = true;
      expect(await loading).toBeUndefined();
      await fs.truncate(file, 2 * 1024 * 1024 + 1);
      await expect(readTestFile(uri(file), token)).rejects.toThrow("2 MiB");
      const handle = await fs.open(file, "r");
      try {
        const read = vi.spyOn(handle, "read");
        await expect(readTestText(handle, 5)).rejects.toThrow("changed");
        expect(read).toHaveBeenCalledWith(expect.any(Buffer), 0, 6, 0);
      } finally {
        await handle.close();
      }
      mocks.getWorkspaceFolder.mockReturnValueOnce(undefined);
      await expect(readTestFile(uri(file), token)).rejects.toThrow("workspace");
    } finally {
      await fs.rm(root, { recursive: true, force: true });
    }
  });
  it("finds tests with the configured prefix in a closed file", async () => {
    const root = await fs.mkdtemp(join(tmpdir(), "sky-closed-"));
    try {
      const file = join(root, "a_test.star");
      await fs.writeFile(join(root, "sky.toml"), '[test]\nprefix = "check_"\n');
      await fs.writeFile(file, "def check_a():\n    pass\ndef test_b():\n    pass\n");
      mocks.getWorkspaceFolder.mockReturnValue({ uri: uri(root) });
      const read = await readTestFile(uri(file), token);
      expect(read?.spans.map(({ name }) => name)).toEqual(["check_a"]);
    } finally {
      await fs.rm(root, { recursive: true, force: true });
    }
  });
  it("rejects a test reached through an external parent symlink", async () => {
    const dir = await fs.mkdtemp(join(tmpdir(), "sky-path-"));
    try {
      const root = join(dir, "root");
      await fs.mkdir(root);
      await fs.writeFile(join(dir, "test_one.star"), "def test_external(): pass");
      await fs.symlink(dir, join(root, "external"), "dir");
      mocks.getWorkspaceFolder.mockReturnValueOnce({ uri: uri(root) });
      await expect(readTestFile(uri(join(root, "external/test_one.star")), token)).rejects.toThrow(
        "workspace"
      );
    } finally {
      await fs.rm(dir, { recursive: true, force: true });
    }
  });
});
