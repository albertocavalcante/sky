import * as fs from "node:fs/promises";
import * as os from "node:os";
import * as path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as vscode from "vscode";

vi.mock("vscode", () => ({
  ["Uri"]: { file: (fsPath: string): object => ({ fsPath }) },
  workspace: { textDocuments: [], getWorkspaceFolder: (): undefined => undefined },
  ["TestCoverageCount"]: class {
    constructor(
      public covered: number,
      public total: number
    ) {}
  },
  ["FileCoverage"]: class {
    constructor(
      public uri: vscode.Uri,
      public statementCoverage: vscode.TestCoverageCount
    ) {}
  },
  ["Position"]: class {
    constructor(
      public line: number,
      public character: number
    ) {}
  },
  ["StatementCoverage"]: class {
    constructor(
      public executed: number,
      public location: vscode.Position
    ) {}
  },
}));

import { CoverageRun, loadDetailedCoverage } from "./coverage";

const directories: string[] = [];
afterEach(async () => {
  await Promise.all(
    directories
      .splice(0)
      .map(async (directory) => fs.rm(directory, { recursive: true, force: true }))
  );
});

async function fixture(): Promise<{ root: string; uri: vscode.Uri }> {
  const root = await fs.mkdtemp(path.join(os.tmpdir(), "sky-coverage-test-"));
  directories.push(root);
  const file = path.join(root, "example.star");
  await fs.writeFile(file, "x = 1\n");
  return { root, uri: vscode.Uri.file(file) };
}

function writer(value: unknown, captured: string[]): (profile: string) => Promise<void> {
  return async (profile) => {
    expect(path.isAbsolute(profile)).toBe(true);
    captured.push(profile);
    await fs.writeFile(profile, JSON.stringify(value));
  };
}

function profile(files: unknown[]): object {
  return { ["schema_version"]: 2, files };
}

describe("coverage", () => {
  it("unions coverage from two different test files", async () => {
    const { root, uri } = await fixture();
    const second = path.join(root, "second_test.star");
    await fs.writeFile(second, "pass\n");
    const coverage = new CoverageRun();
    await coverage.collect(
      uri,
      root,
      writer(profile([{ path: "example.star", lines: { ["1"]: 1, ["2"]: 0 } }]), []),
      () => true
    );
    await coverage.collect(
      vscode.Uri.file(second),
      root,
      writer(profile([{ path: "example.star", lines: { ["1"]: 0, ["2"]: 1 } }]), []),
      () => true
    );
    const addCoverage = vi.fn();
    const appendOutput = vi.fn();
    coverage.noteThresholdMiss();
    coverage.publish({ addCoverage, appendOutput } as unknown as vscode.TestRun);
    expect(addCoverage).toHaveBeenCalledOnce();
    expect(appendOutput).toHaveBeenCalledWith(expect.stringContaining("2/2 lines covered"));
    expect(appendOutput).toHaveBeenCalledWith(
      expect.stringContaining("not a suite threshold result")
    );
    expect((addCoverage.mock.calls[0]?.[0] as vscode.FileCoverage).statementCoverage).toMatchObject(
      { covered: 2, total: 2 }
    );
  });

  it("merges hits and lazily exposes statement coverage", async () => {
    const { root, uri } = await fixture();
    const coverage = new CoverageRun();
    const paths: string[] = [];
    await coverage.collect(
      uri,
      root,
      writer(profile([{ path: "example.star", lines: { ["1"]: 1, ["2"]: 0 } }]), paths),
      () => true
    );
    await coverage.collect(
      uri,
      root,
      writer(profile([{ path: "example.star", lines: { ["1"]: 2, ["2"]: 1 } }]), paths),
      () => true
    );
    const addCoverage = vi.fn();
    coverage.publish({ addCoverage } as unknown as vscode.TestRun);
    expect(addCoverage).toHaveBeenCalledOnce();
    const file = addCoverage.mock.calls[0]?.[0] as vscode.FileCoverage;
    expect(file.statementCoverage).toMatchObject({ covered: 2, total: 2 });
    const statements = loadDetailedCoverage({} as vscode.TestRun, file, {
      isCancellationRequested: false,
    } as vscode.CancellationToken);
    expect(statements).toMatchObject([
      { executed: 3, location: { line: 0 } },
      { executed: 1, location: { line: 1 } },
    ]);
    expect(paths[0]).not.toBe(paths[1]);
    for (const p of paths) {
      await expect(fs.access(p)).rejects.toThrow();
    }
  });

  it("ignores paths outside the file directory and symlinks escaping it", async () => {
    const { root, uri } = await fixture();
    const outside = await fixture();
    await fs.symlink(outside.uri.fsPath, path.join(root, "link.star"));
    const coverage = new CoverageRun();
    await coverage.collect(
      uri,
      root,
      writer(
        profile([
          { path: outside.uri.fsPath, lines: { ["1"]: 1 } },
          { path: "link.star", lines: { ["1"]: 1 } },
        ]),
        []
      ),
      () => true
    );
    const addCoverage = vi.fn();
    coverage.publish({ addCoverage } as unknown as vscode.TestRun);
    expect(addCoverage).not.toHaveBeenCalled();
  });

  it("keeps a clean test that was formatted on save before measurement", async () => {
    const { root, uri } = await fixture();
    const coverage = new CoverageRun();
    coverage.changed(uri);
    await coverage.collect(
      uri,
      root,
      writer(profile([{ path: "example.star", lines: { ["1"]: 1 } }]), []),
      () => true
    );
    const run = { addCoverage: vi.fn(), appendOutput: vi.fn() };
    coverage.publish(run as unknown as vscode.TestRun);
    expect(run.addCoverage).toHaveBeenCalledOnce();
  });

  it("drops hits for a loaded module edited during a run", async () => {
    const { root, uri } = await fixture();
    const library = path.join(root, "library.bzl");
    await fs.writeFile(library, "x = 1");
    const coverage = new CoverageRun();
    await coverage.collect(
      uri,
      root,
      writer(profile([{ path: "library.bzl", lines: { ["1"]: 2 } }]), []),
      () => true
    );
    coverage.changed(vscode.Uri.file(library));
    const run = { addCoverage: vi.fn(), appendOutput: vi.fn() };
    coverage.publish(run as unknown as vscode.TestRun);
    expect(run.addCoverage).not.toHaveBeenCalled();
    expect(run.appendOutput).toHaveBeenCalledOnce();
  });

  it("does not publish aggregate hits after an earlier selection changes", async () => {
    const { root, uri } = await fixture();
    const coverage = new CoverageRun();
    const write = writer(profile([{ path: "example.star", lines: { ["1"]: 1 } }]), []);
    let valid = true;
    await coverage.collect(uri, root, write, () => valid);
    await coverage.collect(uri, root, write, () => true);
    valid = false;
    const run = { addCoverage: vi.fn(), appendOutput: vi.fn() };
    coverage.publish(run as unknown as vscode.TestRun);
    expect(run.addCoverage).not.toHaveBeenCalled();
    expect(run.appendOutput).toHaveBeenCalledOnce();
  });

  it("rejects malformed profiles and cleans output after cancellation or failure", async () => {
    const { root, uri } = await fixture();
    const coverage = new CoverageRun();
    const paths: string[] = [];
    await expect(
      coverage.collect(
        uri,
        root,
        writer(profile([{ path: "example.star", lines: { ["0"]: 1 } }]), paths),
        () => true
      )
    ).rejects.toThrow();
    await coverage.collect(
      uri,
      root,
      writer(profile([{ path: "example.star", lines: { ["1"]: 1 } }]), paths),
      () => false
    );
    const addCoverage = vi.fn();
    coverage.publish({ addCoverage } as unknown as vscode.TestRun);
    expect(addCoverage).not.toHaveBeenCalled();
    for (const p of paths) {
      await expect(fs.access(p)).rejects.toThrow();
    }
  });

  it("rejects oversized profiles and profile symlinks", async () => {
    const { root, uri } = await fixture();
    const coverage = new CoverageRun();
    const paths: string[] = [];
    await expect(
      coverage.collect(
        uri,
        root,
        async (output) => {
          paths.push(output);
          await fs.writeFile(output, Buffer.alloc(10 * 1024 * 1024 + 1));
        },
        () => true
      )
    ).rejects.toThrow("too large");
    await expect(
      coverage.collect(
        uri,
        root,
        async (output) => {
          paths.push(output);
          await fs.symlink(uri.fsPath, output);
        },
        () => true
      )
    ).rejects.toThrow();
    for (const p of paths) {
      await expect(fs.access(p)).rejects.toThrow();
    }
  });
});
