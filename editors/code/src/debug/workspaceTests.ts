import * as vscode from "vscode";
import { findTestFunctions, isStarlarkTestFile, type TestFunctionSpan } from "./logic";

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
  if (
    !vscode.workspace.isTrusted ||
    uri.scheme !== "file" ||
    !isStarlarkTestFile(uri.path) ||
    vscode.workspace.getWorkspaceFolder(uri) === undefined
  ) {
    throw new Error("Not a local workspace test file");
  }
  const stat = await vscode.workspace.fs.stat(uri);
  if (cancelled(token)) {
    return undefined;
  }
  if (stat.type !== vscode.FileType.File || stat.size > MAX_FILE_BYTES) {
    throw new Error("Test file is not a regular file or is too large");
  }
  const bytes = await vscode.workspace.fs.readFile(uri);
  if (cancelled(token)) {
    return undefined;
  }
  if (bytes.byteLength > MAX_FILE_BYTES) {
    throw new Error("Test file is too large");
  }
  const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  return {
    spans: findTestFunctions(text),
    lineLengths: text.split(/\r?\n/u).map((line) => line.length),
  };
}
