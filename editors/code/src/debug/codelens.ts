import { execFile } from "node:child_process";
import { basename, dirname } from "node:path";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { documentTests } from "./discovery";
import { canDebugTest, testLaunchConfiguration } from "./testDebug";
import { isStarlarkTestFile } from "./logic";
import { configuredTestPath, skytestArgs } from "./skytest";
import { onTestPrefixChange } from "./testPrefix";

/** Registers Run Test / Debug Test CodeLenses and commands for Starlark test files. */
export function registerTestCodeLens(ctx: ExtensionContext): void {
  const changed = new vscode.EventEmitter<void>();
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      changed.dispose();
    })
  );
  ctx.registerDisposable(
    vscode.workspace.onDidChangeConfiguration((event) => {
      if (event.affectsConfiguration("sky-starlark.test.codeLens")) {
        changed.fire();
      }
    })
  );
  onTestPrefixChange(ctx, () => {
    changed.fire();
  });
  const provider: vscode.CodeLensProvider = {
    onDidChangeCodeLenses: changed.event,
    provideCodeLenses(document: vscode.TextDocument): vscode.CodeLens[] {
      if (!isTestUri(document.uri)) {
        return [];
      }
      if (
        !vscode.workspace
          .getConfiguration("sky-starlark", document.uri)
          .get<boolean>("test.codeLens", false)
      ) {
        return [];
      }
      const tests = documentTests(document);
      const lenses: vscode.CodeLens[] = [];
      for (const fn of tests) {
        const range = new vscode.Range(fn.line, 0, fn.line, 0);
        lenses.push(
          new vscode.CodeLens(range, {
            title: "$(play) Run Test",
            tooltip: `Run ${fn.name} with skytest`,
            command: "sky-starlark.runTest",
            arguments: [document.uri, fn.name],
          })
        );
        if (!fn.hasParams && canDebugTest(document.uri, fn.name)) {
          lenses.push(
            new vscode.CodeLens(range, {
              title: "$(debug-alt) Debug Test",
              tooltip: `Debug ${fn.name} with skydap`,
              command: "sky-starlark.debugTest",
              arguments: [document.uri, fn.name],
            })
          );
        }
      }
      return lenses;
    },
  };

  ctx.registerDisposable(
    vscode.languages.registerCodeLensProvider({ language: "starlark", scheme: "file" }, provider)
  );

  registerTestCommand(ctx, "sky-starlark.debugTest", async (targetUri, testName) => {
    const folder = vscode.workspace.getWorkspaceFolder(targetUri);
    const started = await vscode.debug.startDebugging(
      folder,
      testLaunchConfiguration(folder, targetUri, testName),
      { suppressSaveBeforeStart: true }
    );
    if (started) {
      await vscode.commands.executeCommand("workbench.view.debug");
    }
  });

  const results = vscode.window.createOutputChannel("Sky - Test Results");
  const lifetime = new AbortController();
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      lifetime.abort();
      results.dispose();
    })
  );
  registerTestCommand(ctx, "sky-starlark.runTest", async (targetUri, testName) => {
    const folder = vscode.workspace.getWorkspaceFolder(targetUri);
    const selector = testName === undefined ? targetUri.fsPath : `${targetUri.fsPath}::${testName}`;
    const file = basename(targetUri.fsPath);
    const title = testName === undefined ? `Run ${file}` : `Run ${testName} (${file})`;

    // VS Code tasks may save every editor before launch. Run the selected
    // test directly so only the document validated below can be saved.
    await vscode.window.withProgress(
      { location: vscode.ProgressLocation.Notification, title, cancellable: true },
      async (_, token) => {
        const abort = new AbortController();
        const signal = AbortSignal.any([lifetime.signal, abort.signal]);
        if (token.isCancellationRequested || signal.aborted) {
          return;
        }
        const subscription = token.onCancellationRequested(() => {
          abort.abort();
        });
        try {
          const text = await runSelection(
            selector,
            folder?.uri.fsPath ?? dirname(targetUri.fsPath),
            signal
          );
          if (!lifetime.signal.aborted) {
            results.appendLine(`\n${title}\n${text}`);
            results.show(true);
          }
        } finally {
          subscription.dispose();
        }
      }
    );
  });
}

async function runSelection(selector: string, cwd: string, signal: AbortSignal): Promise<string> {
  return new Promise((resolve) => {
    execFile(
      configuredTestPath(),
      skytestArgs([selector]),
      { cwd, signal, maxBuffer: 16 * 1024 * 1024 },
      (error, stdout, stderr) => {
        const status = signal.aborted
          ? "Test run cancelled."
          : error
            ? "Test run failed. " + (stderr.trim() ? "" : error.message)
            : "Test run completed.";
        resolve([stdout.trimEnd(), stderr.trimEnd(), status].filter(Boolean).join("\n"));
      }
    );
  });
}

/** Both palette and inline actions must validate the selection before any side effect. */
function registerTestCommand(
  ctx: ExtensionContext,
  command: string,
  launch: (uri: vscode.Uri, testName: string | undefined) => Promise<void>
): void {
  ctx.registerCommand(command, async (...args: unknown[]) => {
    if (!vscode.workspace.isTrusted) {
      void vscode.window.showWarningMessage("Trust this workspace before running Starlark tests.");
      return;
    }

    // Only a palette invocation can fall back to the active editor.
    const uri = args.length === 0 ? vscode.window.activeTextEditor?.document.uri : args[0];
    const name = args[1];
    if (
      !(uri instanceof vscode.Uri) ||
      !isTestUri(uri) ||
      args.length > 2 ||
      (name !== undefined && (typeof name !== "string" || !/^[\p{L}_][\p{L}\p{Nd}_]*$/u.test(name)))
    ) {
      void vscode.window.showWarningMessage(
        "Open a saved *_test.star or test_*.star file to run tests."
      );
      return;
    }

    const doc = vscode.workspace.textDocuments.find(
      (item) => item.uri.toString() === uri.toString()
    );
    if (doc && !(await saveTestDocument(doc))) {
      void vscode.window.showWarningMessage("Save the test file and try again.");
      return;
    }
    await launch(uri, name);
  });
}

async function saveTestDocument(doc: vscode.TextDocument): Promise<boolean> {
  try {
    const saved = doc.isDirty ? await doc.save() : true;
    return saved && !doc.isClosed && !doc.isDirty;
  } catch {
    return false;
  }
}

function isTestUri(uri: vscode.Uri): boolean {
  return uri.scheme === "file" && isStarlarkTestFile(uri.fsPath);
}
