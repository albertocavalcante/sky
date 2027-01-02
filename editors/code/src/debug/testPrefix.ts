import { existsSync, readFileSync, realpathSync, statSync } from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { parse } from "smol-toml";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";

const DEFAULT_PREFIX = "test_";
const CONFIG_NAMES = ["config.sky", "sky.star", "sky.toml"];
const MAX_CONFIG_BYTES = 1024 * 1024;

/** One entry per directory that skytest starts in. */
const prefixes = new Map<string, string>();
const listeners = new Set<() => void>();

/**
 * The function prefix skytest uses for this file. Runs start in the workspace
 * folder, so the search starts there too. Only sky.toml is read: finding the
 * prefix in config.sky or sky.star would mean running project code.
 */
export function testPrefix(uri: vscode.Uri): string {
  const cwd = vscode.workspace.getWorkspaceFolder(uri)?.uri.fsPath ?? dirname(uri.fsPath);
  let prefix = prefixes.get(cwd);
  if (prefix === undefined) {
    prefix = readPrefix(cwd);
    prefixes.set(cwd, prefix);
  }
  return prefix;
}

/** Calls listener when a test file may have got another prefix. */
export function onTestPrefixChange(ctx: ExtensionContext, listener: () => void): void {
  listeners.add(listener);
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      listeners.delete(listener);
    })
  );
}

/** Keeps the prefixes current. Only files inside the workspace are watched. */
export function watchTestPrefixes(ctx: ExtensionContext): void {
  const changed = (uri: vscode.Uri): void => {
    if (CONFIG_NAMES.includes(basename(uri.fsPath))) {
      recheckTestPrefixes();
    }
  };
  ctx.registerDisposable(ctx.fileWatcher.onDidChange(changed));
  ctx.registerDisposable(ctx.fileWatcher.onDidCreate(changed));
  ctx.registerDisposable(ctx.directoryDeleteWatcher.onDidDelete(changed));
  // A file can now belong to another folder, and so to another config. Edits
  // in a folder that was outside the workspace were not seen either.
  ctx.registerDisposable(
    vscode.workspace.onDidChangeWorkspaceFolders(() => {
      prefixes.clear();
      notify();
    })
  );
}

/** Reads the configs again. Most edits leave the prefix alone, and then the tests stay. */
export function recheckTestPrefixes(): void {
  let changed = false;
  for (const [cwd, previous] of prefixes) {
    const current = readPrefix(cwd);
    if (current !== previous) {
      prefixes.set(cwd, current);
      changed = true;
    }
  }
  if (changed) {
    notify();
  }
}

function notify(): void {
  listeners.forEach((listener) => {
    listener();
  });
}

/**
 * Follows FindConfig in internal/skyconfig/config.go. Any problem gives the
 * default, and running the test then shows the error from skytest.
 */
function readPrefix(cwd: string): string {
  try {
    // skytest sees the real path of its working directory.
    const path = findConfig(realpathSync(cwd));
    if (path?.endsWith(".toml") !== true) {
      return DEFAULT_PREFIX;
    }
    const stat = statSync(path);
    if (!stat.isFile() || stat.size > MAX_CONFIG_BYTES) {
      return DEFAULT_PREFIX;
    }
    const { test } = parse(readFileSync(path, "utf8"));
    // Dates and arrays are objects too, but neither has a string prefix.
    const prefix: unknown = typeof test === "object" ? Reflect.get(test, "prefix") : undefined;
    return typeof prefix === "string" && prefix !== "" ? prefix : DEFAULT_PREFIX;
  } catch {
    return DEFAULT_PREFIX;
  }
}

function findConfig(cwd: string): string | undefined {
  const selected = process.env["SKY_CONFIG"];
  if (selected !== undefined && selected !== "") {
    return resolve(cwd, selected);
  }
  for (let directory = cwd; ; directory = dirname(directory)) {
    const found = CONFIG_NAMES.map((name) => join(directory, name)).filter((path) =>
      existsSync(path)
    );
    if (found.length > 0) {
      // skytest refuses a directory with several config files.
      return found.length === 1 ? found[0] : undefined;
    }
    if (existsSync(join(directory, ".git")) || dirname(directory) === directory) {
      return undefined;
    }
  }
}
