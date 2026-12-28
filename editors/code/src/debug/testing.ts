import { execFile } from "node:child_process";
import { dirname } from "node:path";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { configuredTestPath } from "./codelens";
import { findTestFunctions, isStarlarkTestFile } from "./logic";

interface Test {
  document: vscode.TextDocument;
  item: vscode.TestItem;
}

/** Discover open files only. VS Code owns the gutter, keyboard actions and result history. */
export function registerTests(ctx: ExtensionContext): void {
  const controller = vscode.tests.createTestController("sky-starlark", "Sky - Starlark");
  const files = new Map<vscode.TextDocument, Map<string, Test>>();
  const active = new Set<AbortController>();
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      for (const abort of active) {
        abort.abort();
      }
      controller.dispose();
    })
  );

  function update(document: vscode.TextDocument): void {
    const { uri } = document;
    if (
      uri.scheme !== "file" ||
      document.languageId !== "starlark" ||
      !isStarlarkTestFile(uri.fsPath)
    ) {
      return;
    }
    const previous = files.get(document);
    const tests = new Map<string, Test>();
    for (const { name, line } of findTestFunctions(document.getText())) {
      const id = uri.toString() + "::" + name;
      const item = previous?.get(id)?.item ?? controller.createTestItem(id, name, uri);
      item.range = new vscode.Range(line, 0, line, document.lineAt(line).text.length);
      item.description = vscode.workspace.asRelativePath(uri);
      tests.set(id, { document, item });
    }
    previous?.forEach(({ item }, id) => {
      if (!tests.has(id)) {
        controller.items.delete(id);
      } else {
        controller.invalidateTestResults(item);
      }
    });
    tests.forEach(({ item }, id) => {
      if (previous?.has(id) !== true) {
        controller.items.add(item);
      }
    });
    files.set(document, tests);
  }

  vscode.workspace.textDocuments.forEach(update);
  ctx.registerDisposable(vscode.workspace.onDidOpenTextDocument(update));
  ctx.registerDisposable(
    vscode.workspace.onDidChangeTextDocument(({ document, contentChanges }) => {
      if (contentChanges.length > 0) {
        update(document);
      }
    })
  );
  ctx.registerDisposable(
    vscode.workspace.onDidCloseTextDocument((document) => {
      files.get(document)?.forEach(({ item }) => {
        controller.items.delete(item.id);
      });
      files.delete(document);
    })
  );

  controller.createRunProfile(
    "Run with skytest",
    vscode.TestRunProfileKind.Run,
    async (request, token) => {
      const run = controller.createTestRun(request);
      const abort = new AbortController();
      active.add(abort);
      const cancel = (): void => {
        abort.abort();
      };
      const cancelled = (): boolean =>
        abort.signal.aborted || token.isCancellationRequested || run.token.isCancellationRequested;
      const subscriptions = [
        token.onCancellationRequested(cancel),
        run.token.onCancellationRequested(cancel),
      ];
      try {
        const selected = [...files.values()]
          .flatMap((tests) => [...tests.values()])
          .filter(
            ({ item }) =>
              (request.include?.includes(item) ?? true) && request.exclude?.includes(item) !== true
          );
        for (const { document, item } of selected) {
          if (cancelled()) {
            break;
          }
          if (files.get(document)?.get(item.id)?.item !== item) {
            continue;
          }
          await runTest(
            run,
            { document, item },
            abort.signal,
            () => files.get(document)?.get(item.id)?.item === item
          );
        }
      } finally {
        active.delete(abort);
        subscriptions.forEach((subscription) => {
          subscription.dispose();
        });
        run.end();
      }
    },
    true
  );
}

async function runTest(
  run: vscode.TestRun,
  { document, item }: Test,
  signal: AbortSignal,
  current: () => boolean
): Promise<void> {
  run.started(item);
  let version = document.version;
  const stale = (): boolean =>
    signal.aborted || !current() || document.isClosed || document.version !== version;
  try {
    if (document.isDirty && !(await document.save())) {
      throw new Error("Save the test file and try again.");
    }
    // Saving may format the file. Only run the same test on a clean buffer.
    version = document.version;
    if (stale() || document.isDirty) {
      run.skipped(item);
      return;
    }
    const result = await execute(document.uri, item.label, signal);
    if (stale()) {
      run.skipped(item);
      return;
    }
    run.appendOutput(result.output.replace(/\r?\n/gu, "\r\n") + "\r\n", undefined, item);
    if (result.failure) {
      run.failed(item, new vscode.TestMessage(result.failure));
    } else if (result.skipped) {
      run.skipped(item);
    } else {
      run.passed(item);
    }
  } catch (error) {
    if (stale()) {
      run.skipped(item);
    } else {
      run.errored(
        item,
        new vscode.TestMessage(error instanceof Error ? error.message : String(error))
      );
    }
  }
}

interface Result {
  output: string;
  failure: string;
  skipped: boolean;
}

async function execute(uri: vscode.Uri, name: string, signal: AbortSignal): Promise<Result> {
  if (uri.fsPath.includes("::")) {
    throw new Error("Rename the file or folder containing '::' before running a test.");
  }
  const cwd = vscode.workspace.getWorkspaceFolder(uri)?.uri.fsPath ?? dirname(uri.fsPath);
  const args = ["-json", uri.fsPath + "::" + name];
  return new Promise((resolve, reject) => {
    execFile(configuredTestPath(), args, { cwd, signal }, (error, stdout, stderr) => {
      if (error && error.code !== 1) {
        reject(new Error(stderr || "Check sky-starlark.test.path. " + error.message));
        return;
      }
      try {
        resolve(readResult(stdout, name, error !== null, stderr));
      } catch (cause) {
        reject(cause instanceof Error ? cause : new Error(String(cause)));
      }
    });
  });
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

// A selector can expand into multiple parameterized cases. Never infer a pass
// from the exit code alone (a skip or an empty selection can also exit zero).
function readResult(stdout: string, name: string, failed: boolean, stderr: string): Result {
  const invalid = new Error(
    stderr || "No valid result for " + name + ". Check your skytest version."
  );
  let report: unknown;
  try {
    report = JSON.parse(stdout);
  } catch {
    throw invalid;
  }
  if (!isRecord(report) || !Array.isArray(report["results"]) || report["results"].length !== 1) {
    throw invalid;
  }
  const file: unknown = report["results"][0];
  if (!isRecord(file) || !Array.isArray(file["tests"]) || file["tests"].length === 0) {
    throw invalid;
  }
  const errors: string[] = [];
  const output: string[] = [stderr];
  if (typeof file["output"] === "string") {
    output.push(file["output"]);
  }
  let skipped = true;
  for (const test of file["tests"] as unknown[]) {
    if (
      !isRecord(test) ||
      typeof test["name"] !== "string" ||
      (test["name"] !== name && !test["name"].startsWith(name + "[")) ||
      typeof test["passed"] !== "boolean"
    ) {
      throw invalid;
    }
    if (typeof test["output"] === "string") {
      output.push(test["output"]);
    }
    const status = test["skipped"] === true ? "SKIP" : test["passed"] ? "PASS" : "FAIL";
    output.push(status + "  " + test["name"]);
    if (test["skipped"] !== true) {
      skipped = false;
      if (!test["passed"]) {
        errors.push(
          typeof test["error"] === "string" && test["error"]
            ? test["error"]
            : test["name"] + " failed"
        );
      }
    }
  }
  if (failed && errors.length === 0) {
    throw invalid;
  }
  return { output: output.filter(Boolean).join("\n"), failure: errors.join("\n"), skipped };
}
