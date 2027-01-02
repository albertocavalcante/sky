import { basename } from "node:path";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { documentTests } from "./discovery";
import { testLaunchConfiguration } from "./testDebug";
import { isStarlarkTestFile } from "./logic";

const TEST_BINARY_NAME = "skytest";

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
        if (!fn.hasParams) {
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
      testLaunchConfiguration(folder, targetUri, testName)
    );
    if (started) {
      await vscode.commands.executeCommand("workbench.view.debug");
    }
  });

  registerTestCommand(ctx, "sky-starlark.runTest", async (targetUri, testName) => {
    const folder = vscode.workspace.getWorkspaceFolder(targetUri);
    const command = configuredTestPath();
    const selector = testName === undefined ? targetUri.fsPath : `${targetUri.fsPath}::${testName}`;
    const args = [selector];

    const options: vscode.ProcessExecutionOptions =
      folder !== undefined ? { cwd: folder.uri.fsPath } : {};
    const execution = new vscode.ProcessExecution(command, args, options);
    const fileLabel = basename(targetUri.fsPath);
    const task = new vscode.Task(
      { type: "sky-starlark-test", file: targetUri.fsPath, testName: testName ?? "" },
      folder ?? vscode.TaskScope.Workspace,
      testName !== undefined ? `Run ${testName} (${fileLabel})` : `Run ${fileLabel}`,
      "Sky - Starlark",
      execution
    );
    await vscode.tasks.executeTask(task);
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
      (name !== undefined && (typeof name !== "string" || !/^[A-Za-z_][A-Za-z0-9_]*$/u.test(name)))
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

export function configuredTestPath(): string {
  const configured =
    vscode.workspace.getConfiguration("sky-starlark").get<string>("test.path") ?? "";
  return configured || TEST_BINARY_NAME;
}
