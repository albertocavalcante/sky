import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as vscode from "vscode";

const mocks = vi.hoisted(() => ({
  findFiles: vi.fn(),
  stat: vi.fn(),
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
  ["FileType"]: { ["File"]: 1 },
  workspace: {
    get isTrusted(): boolean {
      return mocks.workspace.isTrusted;
    },
    get workspaceFolders(): typeof mocks.workspace.workspaceFolders {
      return mocks.workspace.workspaceFolders;
    },
    findFiles: mocks.findFiles,
    getWorkspaceFolder: mocks.getWorkspaceFolder,
    fs: { stat: mocks.stat, readFile: mocks.readFile },
  },
}));
import { findTestFiles, readTestFile } from "./workspaceTests";
const uri = (path: string, scheme = "file"): vscode.Uri =>
  ({
    path,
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
    mocks.stat.mockResolvedValue({ type: 1, size: 20 });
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
  it("scans one selected file", async () => {
    expect(await readTestFile(uri("/project/test_one.star"), token)).toEqual({
      spans: [{ name: "test_one", line: 0, hasParams: false }],
      lineLengths: [15, 8, 0],
    });
    expect(mocks.readFile).toHaveBeenCalledTimes(1);
  });
  it("rejects files outside the workspace, non-regular and oversized files", async () => {
    mocks.getWorkspaceFolder.mockReturnValueOnce(undefined);
    await expect(readTestFile(uri("/other/test_one.star"), token)).rejects.toThrow();
    mocks.stat.mockResolvedValueOnce({ type: 65, size: 20 });
    await expect(readTestFile(uri("/project/test_one.star"), token)).rejects.toThrow();
    mocks.stat.mockResolvedValueOnce({ type: 1, size: 2 * 1024 * 1024 + 1 });
    await expect(readTestFile(uri("/project/test_one.star"), token)).rejects.toThrow();
    expect(mocks.readFile).not.toHaveBeenCalled();
  });
  it("rejects overflow instead of silently returning an incomplete index", async () => {
    mocks.findFiles.mockResolvedValue(
      Array.from({ length: 10_001 }, () => uri("/project/test_one.star"))
    );
    await expect(findTestFiles(token)).rejects.toThrow("Too many test files");
  });
  it("checks the bytes again after reading", async () => {
    mocks.readFile.mockResolvedValue(new Uint8Array(2 * 1024 * 1024 + 1));
    await expect(readTestFile(uri("/project/test_one.star"), token)).rejects.toThrow("too large");
  });
  it("stops after cancellation during stat", async () => {
    const cancel = { isCancellationRequested: false } as vscode.CancellationToken;
    mocks.stat.mockImplementation(async () => {
      (cancel as { isCancellationRequested: boolean }).isCancellationRequested = true;
      return await Promise.resolve({ type: 1, size: 20 });
    });
    expect(await readTestFile(uri("/project/test_one.star"), cancel)).toBeUndefined();
    expect(mocks.readFile).not.toHaveBeenCalled();
  });
});
