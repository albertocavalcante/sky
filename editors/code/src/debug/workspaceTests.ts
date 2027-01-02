import { constants } from "node:fs";
import * as fs from "node:fs/promises";
import { isAbsolute, relative, resolve, sep } from "node:path";
import * as vscode from "vscode";
import { findTestFunctions, isStarlarkTestFile, type TestFunctionSpan } from "./logic";
import { testPrefix } from "./testPrefix";

const MAX_FILES_PER_ROOT = 10_000;
const MAX_FILE_BYTES = 2 * 1024 * 1024;
const TEST_GLOB = "**/{test_*.star,*_test.star}";
const EXCLUDE_GLOB = "**/{node_modules,vendor,.git,bazel-*,buck-out,build,dist,target}/**";

function cancelled(token: vscode.CancellationToken): boolean {
  return token.isCancellationRequested;
}

export interface WorkspaceTestFile {
  spans: TestFunctionSpan[];
  lineLengths: number[];
}

/** Enumerate names only, on demand. Never open documents or start the language server. */
export async function findTestFiles(token: vscode.CancellationToken): Promise<vscode.Uri[]> {
  if (!vscode.workspace.isTrusted || cancelled(token)) {
    return [];
  }
  const files = new Map<string, vscode.Uri>();
  for (const folder of vscode.workspace.workspaceFolders ?? []) {
    if (folder.uri.scheme !== "file") {
      continue;
    }
    const matches = await vscode.workspace.findFiles(
      new vscode.RelativePattern(folder, TEST_GLOB),
      EXCLUDE_GLOB,
      MAX_FILES_PER_ROOT + 1,
      token
    );
    if (cancelled(token)) {
      return [];
    }
    if (matches.length > MAX_FILES_PER_ROOT) {
      throw new Error("Too many test files in workspace folder");
    }
    for (const uri of matches) {
      if (uri.scheme === "file" && isStarlarkTestFile(uri.path)) {
        files.set(uri.toString(), uri);
      }
    }
  }
  return [...files.values()];
}

/** Read and scan one selected closed file. Undefined means the request was cancelled. */
export async function readTestFile(
  uri: vscode.Uri,
  token: vscode.CancellationToken
): Promise<WorkspaceTestFile | undefined> {
  if (cancelled(token)) {
    return undefined;
  }
  const real = await workspacePath(uri);
  if (cancelled(token)) {
    return undefined;
  }
  return scan(real, uri, token);
}

export async function workspacePath(uri: vscode.Uri): Promise<string> {
  const folder = vscode.workspace.getWorkspaceFolder(uri);
  if (
    !vscode.workspace.isTrusted ||
    uri.scheme !== "file" ||
    folder?.uri.scheme !== "file" ||
    !isStarlarkTestFile(uri.fsPath)
  ) {
    throw new Error("Not a local workspace test file.");
  }
  const root = folder.uri.fsPath;
  const rel = relative(root, uri.fsPath);
  const [base, real] = await Promise.all([fs.realpath(root), fs.realpath(uri.fsPath)]);
  if (
    isAbsolute(rel) ||
    rel === ".." ||
    rel.startsWith(".." + sep) ||
    real !== resolve(base, rel)
  ) {
    throw new Error("Test file must be inside the workspace without linked paths.");
  }
  return real;
}

async function scan(
  real: string,
  uri: vscode.Uri,
  token: vscode.CancellationToken
): Promise<WorkspaceTestFile | undefined> {
  const handle = await fs.open(
    real,
    constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK
  );
  let text: string;
  try {
    const stat = await handle.stat();
    if (!stat.isFile()) {
      throw new Error("Select a regular test file.");
    }
    if (stat.size > MAX_FILE_BYTES) {
      throw new Error("This file exceeds 2 MiB. Open it in the editor to discover its tests.");
    }
    // Confirm the path still names the opened file before reading any bytes.
    const check = await fs.lstat(real);
    if (
      check.dev !== stat.dev ||
      check.ino !== stat.ino ||
      (await fs.realpath(uri.fsPath)) !== real
    ) {
      throw new Error("Test file changed during discovery. Refresh tests.");
    }
    if (cancelled(token)) {
      return undefined;
    }
    text = await readTestText(handle, stat.size);
  } finally {
    await handle.close();
  }
  if (cancelled(token)) {
    return undefined;
  }
  return {
    spans: findTestFunctions(text, testPrefix(uri)),
    lineLengths: text.split(/\r?\n/u).map((line) => line.length),
  };
}

/** Read at most the measured length plus a single byte to detect growth. */
export async function readTestText(handle: fs.FileHandle, size: number): Promise<string> {
  const data = Buffer.alloc(size + 1);
  let used = 0;
  while (used < data.length) {
    const chunk = await handle.read(data, used, data.length - used, used);
    if (chunk.bytesRead === 0) {
      break;
    }
    used += chunk.bytesRead;
  }
  if (used !== size) {
    throw new Error("Test file changed during discovery. Refresh tests.");
  }
  return new TextDecoder("utf-8", { fatal: true }).decode(data.subarray(0, used));
}
