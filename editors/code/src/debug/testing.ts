import { execFile } from "node:child_process";
import { dirname } from "node:path";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { CoverageRun, loadDetailedCoverage } from "./coverage";
import { debugTest } from "./testDebug";
import { workspacePath } from "./workspaceTests";
import { createTestTree, type TestFile } from "./testTree";
import { configuredTestPath } from "./codelens";

/** VS Code owns the gutter, keyboard actions and result history. */
export function registerTests(ctx: ExtensionContext): void {
  const controller = vscode.tests.createTestController("sky-starlark", "Sky - Starlark");
  const debuggable = new vscode.TestTag("sky-debuggable");
  const { files, resolve, flush } = createTestTree(ctx, controller, debuggable);
  const active = new Set<AbortController>();
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      for (const abort of active) {
        abort.abort();
      }
      controller.dispose();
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
        const groups = new Map<TestFile, Set<vscode.TestItem>>();
        const excluded = new Set(request.exclude);
        for (const item of request.include ?? []) {
          const file = item.uri && files.get(item.uri.toString());
          if (!file || excluded.has(item)) {
            continue;
          }
          const group = groups.get(file) ?? new Set<vscode.TestItem>();
          group.add(item);
          groups.set(file, group);
        }
        const candidates = request.include === undefined ? [...files.values()] : groups.keys();
        for (const file of candidates) {
          if (cancelled()) {
            break;
          }
          if (excluded.has(file.node) || files.get(file.node.id) !== file) {
            continue;
          }
          const group = groups.get(file);
          const all = !group || group.has(file.node);
          if (all && !file.loaded) {
            await resolve(file, token);
          }
          if (cancelled()) {
            break;
          }
          flush(file);
          if (!file.loaded) {
            if (file.node.error !== undefined && all) {
              run.errored(file.node, new vscode.TestMessage(file.node.error));
            }
            continue;
          }
          const items = [...(all ? file.tests.values() : group)].filter(
            (item) =>
              !excluded.has(item) &&
              file.tests.get(item.id) === item &&
              (!debug || item.tags.length > 0)
          );
          if (items.length === 0) {
            continue;
          }
          const document = file.document;
          // A debugger launch accepts one testName. Never start multiple
          // sessions at once or debug a test that gained parameters on save.
          for (const selected of debug ? items.map((item) => [item]) : [items]) {
            if (cancelled()) {
              break;
            }
            const current = (): boolean => {
              flush(file);
              return selected.every(
                (item) =>
                  file.document === document &&
                  file.tests.get(item.id) === item &&
                  (!debug || item.tags.length > 0)
              );
            };
            if (current()) {
              await runFile(run, file, selected, abort.signal, current, debug, coverage);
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
  file: TestFile,
  items: vscode.TestItem[],
  signal: AbortSignal,
  current: () => boolean,
  debug: boolean,
  coverage: CoverageRun | undefined
): Promise<void> {
  for (const item of items) {
    run.started(item);
  }
  const document = file.document;
  let version = document?.version;
  const stale = (): boolean =>
    signal.aborted || !current() || document?.isClosed === true || document?.version !== version;
  const skip = (): void => {
    for (const item of items) {
      run.skipped(item);
    }
  };
  try {
    if (!document) {
      // A previously expanded file can have been replaced since discovery.
      await workspacePath(file.uri);
    }
    if (document?.isDirty === true && !(await document.save())) {
      throw new Error("Save the test file and try again.");
    }
    // Saving may format the file. Only run the same selection on a clean buffer.
    version = document?.version;
    if (stale() || document?.isDirty === true) {
      skip();
      return;
    }
    if (debug) {
      const item = items[0];
      if (!item) {
        return;
      }
      const code = await debugTest(file.uri, item.label, signal, run);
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
    const { uri } = file;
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
        const messages = result.failures.map((failure) => failureMessage(file, failure));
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

function failureMessage(document: TestFile, failure: Failure): vscode.TestMessage {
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
