import { execFile } from "node:child_process";
import { dirname } from "node:path";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { CoverageRun, loadDetailedCoverage } from "./coverage";
import { debugTest } from "./testDebug";
import { documentTests } from "./discovery";
import { configuredTestPath } from "./codelens";
import { isStarlarkTestFile } from "./logic";

/** Discover open files only. VS Code owns the gutter, keyboard actions and result history. */
export function registerTests(ctx: ExtensionContext): void {
  const controller = vscode.tests.createTestController("sky-starlark", "Sky - Starlark");
  const debuggable = new vscode.TestTag("sky-debuggable");
  const files = new Map<vscode.TextDocument, Map<string, vscode.TestItem>>();
  const owners = new WeakMap<vscode.TestItem, vscode.TextDocument>();
  const pending = new Map<vscode.TextDocument, ReturnType<typeof setTimeout>>();
  const active = new Set<AbortController>();
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      for (const abort of active) {
        abort.abort();
      }
      pending.forEach((timer) => {
        clearTimeout(timer);
      });
      pending.clear();
      controller.dispose();
    })
  );

  function removeDocument(document: vscode.TextDocument): void {
    cancelUpdate(document);
    files.get(document)?.forEach((item) => {
      owners.delete(item);
      controller.items.delete(item.id);
    });
    files.delete(document);
  }

  function update(document: vscode.TextDocument): void {
    cancelUpdate(document);
    const { uri } = document;
    if (
      uri.scheme !== "file" ||
      document.languageId !== "starlark" ||
      !isStarlarkTestFile(uri.fsPath)
    ) {
      removeDocument(document);
      return;
    }
    const previous = files.get(document);
    const tests = new Map<string, vscode.TestItem>();
    const description = vscode.workspace.asRelativePath(uri);
    const prefix = uri.toString() + "::";
    for (const { name, line, hasParams } of documentTests(document)) {
      const id = prefix + name;
      const item = previous?.get(id) ?? controller.createTestItem(id, name, uri);
      if (hasParams && item.tags.length !== 0) {
        item.tags = [];
      } else if (!hasParams && item.tags.length === 0) {
        item.tags = [debuggable];
      }
      const end = document.lineAt(line).text.length;
      if (item.range?.start.line !== line || item.range.end.character !== end) {
        item.range = new vscode.Range(line, 0, line, end);
      }
      if (item.description !== description) {
        item.description = description;
      }
      tests.set(id, item);
    }
    previous?.forEach((item, id) => {
      if (!tests.has(id)) {
        owners.delete(item);
        controller.items.delete(id);
      }
    });
    tests.forEach((item, id) => {
      if (previous?.has(id) !== true) {
        owners.set(item, document);
        controller.items.add(item);
      }
    });
    files.set(document, tests);
  }

  function cancelUpdate(document: vscode.TextDocument): void {
    const timer = pending.get(document);
    if (timer !== undefined) {
      clearTimeout(timer);
      pending.delete(document);
    }
  }

  function flush(document: vscode.TextDocument): void {
    if (pending.has(document)) {
      update(document);
    }
  }

  vscode.workspace.textDocuments.forEach(update);
  ctx.registerDisposable(vscode.workspace.onDidOpenTextDocument(update));
  ctx.registerDisposable(
    vscode.workspace.onDidChangeTextDocument(({ document, contentChanges }) => {
      const tests = files.get(document);
      if (contentChanges.length === 0 || !tests) {
        return;
      }
      // A changed helper can affect every result. Retire them immediately,
      // then publish the new ranges together after a burst of typing.
      if (!pending.has(document) && tests.size > 0) {
        controller.invalidateTestResults([...tests.values()]);
      }
      cancelUpdate(document);
      pending.set(
        document,
        setTimeout(() => {
          update(document);
        }, 50)
      );
    })
  );
  ctx.registerDisposable(
    vscode.workspace.onDidCloseTextDocument((document) => {
      removeDocument(document);
    })
  );

  controller.createRunProfile(
    "Run with skytest",
    vscode.TestRunProfileKind.Run,
    handler("run"),
    true
  );
  controller.createRunProfile(
    "Debug with skydap",
    vscode.TestRunProfileKind.Debug,
    handler("debug"),
    true,
    debuggable
  );

  const coverageProfile = controller.createRunProfile(
    "Run with skytest coverage",
    vscode.TestRunProfileKind.Coverage,
    handler("coverage"),
    true
  );
  coverageProfile.loadDetailedCoverage = async (
    run,
    file,
    token
  ): Promise<vscode.StatementCoverage[]> => Promise.resolve(loadDetailedCoverage(run, file, token));

  function handler(mode: "run" | "debug" | "coverage"): vscode.TestRunProfile["runHandler"] {
    return async (request, token) => {
      const run = controller.createTestRun(request);
      const debug = mode === "debug";
      const coverage = mode === "coverage" ? new CoverageRun() : undefined;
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
      if (coverage) {
        subscriptions.push(
          vscode.workspace.onDidChangeTextDocument(({ document, contentChanges }) => {
            if (contentChanges.length > 0) {
              coverage.changed(document.uri);
            }
          })
        );
      }
      try {
        const groups = new Map<vscode.TextDocument, vscode.TestItem[]>();
        const excluded = new Set(request.exclude);
        const select = (item: vscode.TestItem): void => {
          const doc = owners.get(item);
          if (!doc || excluded.has(item) || files.get(doc)?.get(item.id) !== item) {
            return;
          }
          if (debug && item.tags.length === 0) {
            return;
          }
          const group = groups.get(doc);
          if (group) {
            group.push(item);
          } else {
            groups.set(doc, [item]);
          }
        };
        if (request.include === undefined) {
          pending.forEach((_timer, document) => {
            flush(document);
          });
          files.forEach((tests) => {
            tests.forEach(select);
          });
        } else {
          new Set(request.include).forEach((item) => {
            const doc = owners.get(item);
            if (doc) {
              flush(doc);
            }
            select(item);
          });
        }
        for (const [document, items] of groups) {
          if (cancelled()) {
            break;
          }
          // A debugger launch accepts one testName. Never start multiple
          // sessions at once or debug a test that gained parameters on save.
          for (const selected of debug ? items.map((item) => [item]) : [items]) {
            if (cancelled()) {
              break;
            }
            const current = (): boolean => {
              flush(document);
              return selected.every(
                (item) =>
                  files.get(document)?.get(item.id) === item && (!debug || item.tags.length > 0)
              );
            };
            if (current()) {
              await runFile(run, document, selected, abort.signal, current, debug, coverage);
            }
          }
        }
        if (!cancelled()) {
          coverage?.publish(run);
        }
      } finally {
        active.delete(abort);
        subscriptions.forEach((subscription) => {
          subscription.dispose();
        });
        run.end();
      }
    };
  }
}

async function runFile(
  run: vscode.TestRun,
  document: vscode.TextDocument,
  items: vscode.TestItem[],
  signal: AbortSignal,
  current: () => boolean,
  debug: boolean,
  coverage: CoverageRun | undefined
): Promise<void> {
  for (const item of items) {
    run.started(item);
  }
  let version = document.version;
  const stale = (): boolean =>
    signal.aborted || !current() || document.isClosed || document.version !== version;
  const skip = (): void => {
    for (const item of items) {
      run.skipped(item);
    }
  };
  try {
    if (document.isDirty && !(await document.save())) {
      throw new Error("Save the test file and try again.");
    }
    // Saving may format the file. Only run the same selection on a clean buffer.
    version = document.version;
    if (stale() || document.isDirty) {
      skip();
      return;
    }
    if (debug) {
      const item = items[0];
      if (!item) {
        return;
      }
      const code = await debugTest(document.uri, item.label, signal, run);
      if (stale()) {
        skip();
        return;
      }
      run.appendOutput((code === 0 ? "PASS  " : "FAIL  ") + item.label + "\r\n", undefined, item);
      if (code === 0) {
        run.passed(item);
      } else {
        run.failed(
          item,
          new vscode.TestMessage(item.label + " failed. See the Debug Console for details.")
        );
      }
      return;
    }
    const { uri } = document;
    const cwd = vscode.workspace.getWorkspaceFolder(uri)?.uri.fsPath ?? dirname(uri.fsPath);
    const names = items.map((item) => item.label);
    let report: Report | undefined;
    if (coverage) {
      try {
        await coverage.collect(
          uri,
          cwd,
          async (options): Promise<void> => {
            report = await execute(uri, names, signal, cwd, options);
          },
          () => !stale()
        );
      } catch (error) {
        if (!report) {
          throw error;
        }
        if (!stale()) {
          run.appendOutput(
            "Coverage unavailable. Check that skytest supports coverage JSON version 2.\r\n"
          );
        }
      }
    } else {
      report = await execute(uri, names, signal, cwd, []);
    }
    if (!report || stale()) {
      skip();
      return;
    }
    if (report.output) {
      run.appendOutput(lines(report.output));
    }
    for (const item of items) {
      const result = report.results.get(item.label);
      if (!result) {
        run.errored(
          item,
          new vscode.TestMessage(
            report.fileError ?? "No result for " + item.label + ". Check the skytest output."
          )
        );
        continue;
      }
      run.appendOutput(lines(result.output.join("\n")), undefined, item);
      if (result.failures.length) {
        const messages = result.failures.map((failure) => failureMessage(document, failure));
        if (report.fileError !== undefined) {
          messages.push(new vscode.TestMessage(report.fileError));
        }
        run.failed(item, messages.length === 1 && messages[0] ? messages[0] : messages);
      } else if (report.fileError !== undefined) {
        run.errored(item, new vscode.TestMessage(report.fileError));
      } else if (result.skipped) {
        run.skipped(item);
      } else {
        run.passed(item);
      }
    }
  } catch (error) {
    if (stale()) {
      skip();
      return;
    }
    const message = new vscode.TestMessage(error instanceof Error ? error.message : String(error));
    for (const item of items) {
      run.errored(item, message);
    }
  }
}

function lines(text: string): string {
  return text.replace(/\r?\n/gu, "\r\n") + "\r\n";
}

interface Failure {
  message: string;
  line: unknown;
  actual: unknown;
  expected: unknown;
}

function failureMessage(document: vscode.TextDocument, failure: Failure): vscode.TestMessage {
  const { message, line, expected, actual } = failure;
  const detail =
    typeof expected === "string" && typeof actual === "string"
      ? vscode.TestMessage.diff(message, expected, actual)
      : new vscode.TestMessage(message);
  // Line numbers belong to this test file. Never open a path from runner output.
  if (
    typeof line === "number" &&
    Number.isInteger(line) &&
    line > 0 &&
    line <= document.lineCount
  ) {
    detail.location = new vscode.Location(document.uri, new vscode.Range(line - 1, 0, line - 1, 0));
  }
  return detail;
}

interface Result {
  output: string[];
  failures: Failure[];
  skipped: boolean;
}
interface Report {
  output: string;
  fileError?: string;
  results: Map<string, Result>;
}

// Keep a file's selectors together so file-scoped fixtures have CLI semantics.
async function execute(
  uri: vscode.Uri,
  names: string[],
  signal: AbortSignal,
  cwd: string,
  options: string[]
): Promise<Report> {
  if (uri.fsPath.includes("::")) {
    throw new Error("Rename the file or folder containing '::' before running a test.");
  }
  const args = ["-json", ...options, ...names.map((name) => uri.fsPath + "::" + name)];
  return new Promise((resolve, reject) => {
    execFile(
      configuredTestPath(),
      args,
      { cwd, signal, maxBuffer: 16 * 1024 * 1024 },
      (error, stdout, stderr) => {
        if (error && error.code !== 1 && error.code !== 2) {
          reject(new Error(stderr || "Could not run skytest. " + error.message));
          return;
        }
        try {
          const profile = options.find((option) => option.startsWith("-coverprofile="));
          // The CLI advertises an output file that we remove after collecting it.
          const diagnostics =
            profile !== undefined
              ? stderr
                  .split(/\r?\n/u)
                  .filter(
                    (line) =>
                      line !==
                      "skytest: coverage written to " + profile.slice("-coverprofile=".length)
                  )
                  .join("\n")
                  .trimEnd()
              : stderr;
          resolve(readReport(stdout, names, error !== null, diagnostics));
        } catch (cause) {
          reject(cause instanceof Error ? cause : new Error(String(cause)));
        }
      }
    );
  });
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function readReport(stdout: string, names: string[], failed: boolean, stderr: string): Report {
  const invalid = new Error(stderr || "No valid test report. Check your skytest version.");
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
  if (!isRecord(file) || !Array.isArray(file["tests"])) {
    throw invalid;
  }
  const fileErrors: string[] = [];
  if (typeof file["setup_error"] === "string" && file["setup_error"]) {
    fileErrors.push("setup failed: " + file["setup_error"]);
  }
  if (typeof file["teardown_error"] === "string" && file["teardown_error"]) {
    fileErrors.push("teardown failed: " + file["teardown_error"]);
  }
  const fileError = fileErrors.join("\n");
  if (file["tests"].length === 0) {
    if (fileError) {
      throw new Error(fileError);
    }
    throw invalid;
  }
  const selected = new Set(names);
  const results = new Map<string, Result>();
  let hasFailure = false;
  for (const test of file["tests"] as unknown[]) {
    if (
      !isRecord(test) ||
      typeof test["name"] !== "string" ||
      typeof test["passed"] !== "boolean"
    ) {
      throw invalid;
    }
    // One selector can expand to several test_name[case] results.
    const fullName = test["name"];
    const name = fullName.replace(/\[.*\]$/su, "");
    if (!selected.has(name)) {
      if (
        fullName === "load file" &&
        !test["passed"] &&
        typeof test["error"] === "string" &&
        test["error"]
      ) {
        throw new Error(test["error"]);
      }
      throw invalid;
    }
    const result: Result = results.get(name) ?? { output: [], failures: [], skipped: true };
    results.set(name, result);
    if (typeof test["output"] === "string") {
      result.output.push(test["output"]);
    }
    const status = test["skipped"] === true ? "SKIP" : test["passed"] ? "PASS" : "FAIL";
    result.output.push(status + "  " + fullName);
    if (status !== "SKIP") {
      result.skipped = false;
    }
    if (status === "FAIL") {
      hasFailure = true;
      result.failures.push({
        message:
          typeof test["error"] === "string" && test["error"] ? test["error"] : fullName + " failed",
        line: test["line"],
        expected: test["expected"],
        actual: test["actual"],
      });
    }
  }
  // A missing selector can produce a partial JSON report and nonzero status.
  if (failed && !hasFailure && !fileError && results.size === selected.size) {
    throw invalid;
  }
  const output = typeof file["output"] === "string" ? file["output"] : "";
  return {
    results,
    ...(fileError ? { fileError } : {}),
    output: [stderr, output].filter(Boolean).join("\n"),
  };
}
