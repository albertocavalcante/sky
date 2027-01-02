import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { documentTests } from "./discovery";
import { isStarlarkTestFile, type TestFunctionSpan } from "./logic";
import { canDebugTest } from "./testDebug";
import { onTestPrefixChange, recheckTestPrefixes } from "./testPrefix";
import { findTestFiles, readTestFile } from "./workspaceTests";

export interface TestFile {
  uri: vscode.Uri;
  node: vscode.TestItem;
  tests: Map<string, vscode.TestItem>;
  document?: vscode.TextDocument;
  version: number;
  lineCount: number;
  indexed: boolean;
  loaded: boolean;
}

// Only an explicit refresh searches the workspace. Expanding a file reads
// its declarations without opening an editor or notifying the language server.
export function createTestTree(
  ctx: ExtensionContext,
  controller: vscode.TestController,
  debuggable: vscode.TestTag
): {
  files: Map<string, TestFile>;
  resolve: (file: TestFile, token: vscode.CancellationToken) => Promise<void>;
  flush: (file: TestFile) => void;
} {
  const files = new Map<string, TestFile>();
  const pending = new Map<vscode.TextDocument, ReturnType<typeof setTimeout>>();
  // Record only deletes that race the active search. A build removing an
  // unrelated output file should neither restart discovery nor walk the tree.
  let scanning: Set<string> | undefined;
  const directories = new Set<string>();
  let disposed = false;
  const get = (uri: vscode.Uri): TestFile => {
    const key = uri.toString();
    const existing = files.get(key);
    if (existing) {
      return existing;
    }
    const node = controller.createTestItem(key, vscode.workspace.asRelativePath(uri, true), uri);
    node.canResolveChildren = true;
    const file: TestFile = {
      uri,
      node,
      tests: new Map(),
      version: 0,
      lineCount: 0,
      indexed: false,
      loaded: false,
    };
    files.set(key, file);
    controller.items.add(node);
    return file;
  };
  function cancel(document: vscode.TextDocument): void {
    clearTimeout(pending.get(document));
    pending.delete(document);
  }
  function clear(file: TestFile): void {
    file.version++;
    file.tests.forEach((item) => {
      file.node.children.delete(item.id);
    });
    file.tests.clear();
    file.loaded = false;
    file.node.canResolveChildren = true;
    file.node.error = undefined;
    if (!file.indexed && !file.document) {
      files.delete(file.node.id);
      controller.items.delete(file.node.id);
    }
  }
  function publish(
    file: TestFile,
    spans: readonly TestFunctionSpan[],
    length: (line: number) => number
  ): void {
    const previous = file.tests;
    const tests = new Map<string, vscode.TestItem>();
    for (const { name, line, hasParams } of spans) {
      const canDebug = !hasParams && canDebugTest(file.uri, name);
      const id = file.node.id + "::" + name;
      const item = previous.get(id) ?? controller.createTestItem(id, name, file.uri);
      if (!canDebug && item.tags.length !== 0) {
        item.tags = [];
      } else if (canDebug && item.tags.length === 0) {
        item.tags = [debuggable];
      }
      const end = length(line);
      if (item.range?.start.line !== line || item.range.end.character !== end) {
        item.range = new vscode.Range(line, 0, line, end);
      }
      tests.set(id, item);
      if (!previous.has(id)) {
        file.node.children.add(item);
      }
    }
    previous.forEach((item, id) => {
      if (!tests.has(id)) {
        file.node.children.delete(item.id);
      }
    });
    file.tests = tests;
    file.loaded = true;
    if (file.node.canResolveChildren) {
      file.node.canResolveChildren = false;
    }
    if (file.node.error !== undefined) {
      file.node.error = undefined;
    }
  }
  function close(document: vscode.TextDocument): void {
    cancel(document);
    const file = files.get(document.uri.toString());
    if (file?.document !== document) {
      return;
    }
    delete file.document;
    clear(file);
  }
  function update(document: vscode.TextDocument): void {
    cancel(document);
    const { uri } = document;
    if (uri.scheme !== "file" || !isStarlarkTestFile(uri.fsPath)) {
      return;
    }
    if (document.languageId !== "starlark") {
      close(document);
      return;
    }
    const file = get(uri);
    file.version++;
    file.document = document;
    file.lineCount = document.lineCount;
    publish(file, documentTests(document), (line) => document.lineAt(line).text.length);
  }
  function flush(file: TestFile): void {
    if (file.document && pending.has(file.document)) {
      update(file.document);
    }
  }
  const lifetime = new vscode.CancellationTokenSource();
  async function resolve(file: TestFile, token: vscode.CancellationToken): Promise<void> {
    flush(file);
    if (file.loaded || file.document || disposed) {
      return;
    }
    const version = file.version;
    const current = (): boolean =>
      !disposed && !token.isCancellationRequested && file.version === version && !file.loaded;
    try {
      const result = await readTestFile(file.uri, token);
      if (!result || !current()) {
        return;
      }
      file.lineCount = result.lineLengths.length;
      publish(file, result.spans, (line) => result.lineLengths[line] ?? 0);
    } catch (error) {
      if (current()) {
        file.node.error = error instanceof Error ? error.message : String(error);
      }
    }
  }
  async function refresh(token: vscode.CancellationToken): Promise<void> {
    recheckTestPrefixes(); // Also finds edits outside the workspace.
    const deleted = new Set<string>();
    scanning = deleted;
    let found: vscode.Uri[];
    try {
      found = await findTestFiles(token);
      if (disposed || scanning !== deleted || token.isCancellationRequested) {
        return;
      }
    } finally {
      if (scanning === deleted) {
        scanning = undefined;
      }
    }
    directories.clear();
    found = found.filter((uri) => {
      const key = uri.toString();
      if (deleted.has(key)) {
        return false;
      }
      for (
        let i = key.lastIndexOf("/");
        i > key.indexOf("://") + 2;
        i = key.lastIndexOf("/", i - 1)
      ) {
        const directory = key.slice(0, i);
        if (deleted.has(directory)) {
          return false;
        }
        directories.add(directory);
      }
      return true;
    });
    const keys = new Set(found.map((uri) => uri.toString()));
    files.forEach((file) => {
      file.indexed = keys.has(file.node.id);
      if (!file.document) {
        clear(file);
      }
    });
    for (const uri of found) {
      get(uri).indexed = true;
    }
  }
  controller.refreshHandler = refresh;
  controller.resolveHandler = async (item): Promise<void> => {
    if (item) {
      const file = files.get(item.id);
      if (file?.node === item) {
        await resolve(file, lifetime.token);
      }
    }
  };
  ctx.registerCommand("sky-starlark.discoverTests", async () => {
    await vscode.commands.executeCommand("workbench.view.extension.test");
    await vscode.window.withProgress(
      {
        location: vscode.ProgressLocation.Notification,
        title: "Finding Starlark tests",
        cancellable: true,
      },
      async (_progress, token) => refresh(token)
    );
  });
  vscode.workspace.textDocuments.forEach(update);
  ctx.registerDisposable(vscode.workspace.onDidOpenTextDocument(update));
  ctx.registerDisposable(vscode.workspace.onDidCloseTextDocument(close));
  ctx.registerDisposable(
    vscode.workspace.onDidChangeTextDocument(({ document, contentChanges }) => {
      if (contentChanges.length === 0) {
        return;
      }
      const file = files.get(document.uri.toString());
      if (file?.document !== document) {
        return;
      }
      if (!pending.has(document) && file.tests.size > 0) {
        controller.invalidateTestResults([...file.tests.values()]);
      }
      cancel(document);
      pending.set(
        document,
        setTimeout(() => {
          update(document);
        }, 50)
      );
    })
  );
  onTestPrefixChange(ctx, () => {
    files.forEach((file) => {
      if (file.document) {
        update(file.document);
      } else {
        clear(file);
      }
    });
  });
  const changed = (uri: vscode.Uri): void => {
    const file = files.get(uri.toString());
    if (file && !file.document) {
      clear(file);
    }
  };
  ctx.registerDisposable(ctx.fileWatcher.onDidChange(changed));
  ctx.registerDisposable(ctx.fileWatcher.onDidCreate(changed));
  ctx.registerDisposable(
    ctx.directoryDeleteWatcher.onDidDelete((uri) => {
      const key = uri.toString();
      scanning?.add(key);
      const direct = files.get(key);
      if (direct) {
        direct.indexed = false;
        if (!direct.document) {
          clear(direct);
        }
      }
      if (!directories.delete(key)) {
        return;
      }
      files.forEach((file) => {
        if (file.node.id.startsWith(key + "/")) {
          file.indexed = false;
          if (!file.document) {
            clear(file);
          }
        }
      });
    })
  );
  ctx.registerDisposable(
    vscode.workspace.onDidChangeWorkspaceFolders(() => {
      scanning = undefined;
      directories.clear();
      files.forEach((file) => {
        file.indexed = false;
        if (!file.document) {
          clear(file);
        } else {
          file.node.label = vscode.workspace.asRelativePath(file.uri, true);
        }
      });
    })
  );
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      disposed = true;
      lifetime.cancel();
      lifetime.dispose();
      pending.forEach((timer) => {
        clearTimeout(timer);
      });
      pending.clear();
      files.clear();
    })
  );
  return { files, resolve, flush };
}
