import { basename } from "node:path";
import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { documentTests } from "./discovery";
import { DEBUG_TYPE, isStarlarkTestFile } from "./logic";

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
      if (document.uri.scheme !== "file" || !isStarlarkTestFile(document.uri.fsPath)) {
        return [];
      }
      if (
        !vscode.workspace
          .getConfiguration("sky-starlark", document.uri)
          .get<boolean>("test.codeLens", true)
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

  ctx.registerCommand("sky-starlark.debugTest", async (...rawArgs: unknown[]): Promise<void> => {
    if (!vscode.workspace.isTrusted) {
      void vscode.window.showWarningMessage(
        "Trust this workspace before debugging Starlark tests."
      );
      return;
    }
    const uri = rawArgs[0] instanceof vscode.Uri ? rawArgs[0] : undefined;
    const testName =
      typeof rawArgs[1] === "string" && rawArgs[1].length > 0 ? rawArgs[1] : undefined;
    const targetUri = await resolveSavedFileUri(uri, "Open a saved Starlark test file to debug.");
    if (targetUri === undefined) {
      return;
    }
    const folder = vscode.workspace.getWorkspaceFolder(targetUri);
    const started = await vscode.debug.startDebugging(folder, {
      type: DEBUG_TYPE,
      name:
        testName !== undefined
          ? `Debug ${testName} (${basename(targetUri.fsPath)})`
          : `Debug ${basename(targetUri.fsPath)}`,
      request: "launch",
      mode: "test",
      program: targetUri.fsPath,
      testName,
      cwd: folder?.uri.fsPath,
      ...(folder?.uri.scheme === "file" && vscode.env.remoteName === undefined
        ? { useTestConfig: true }
        : {}),
    });
    if (started) {
      await vscode.commands.executeCommand("workbench.view.debug");
    }
  });

  ctx.registerCommand("sky-starlark.runTest", async (...rawArgs: unknown[]): Promise<void> => {
    const uri = rawArgs[0] instanceof vscode.Uri ? rawArgs[0] : undefined;
    const testName =
      typeof rawArgs[1] === "string" && rawArgs[1].length > 0 ? rawArgs[1] : undefined;
    const targetUri = await resolveSavedFileUri(uri, "Open a saved Starlark test file to run.");
    if (targetUri === undefined) {
      return;
    }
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

async function resolveSavedFileUri(
  explicitUri: vscode.Uri | undefined,
  emptyWarning: string
): Promise<vscode.Uri | undefined> {
  const targetUri = explicitUri ?? vscode.window.activeTextEditor?.document.uri;
  if (targetUri?.scheme !== "file") {
    void vscode.window.showWarningMessage(emptyWarning);
    return undefined;
  }
  const openDoc = vscode.workspace.textDocuments.find(
    (doc) => doc.uri.toString() === targetUri.toString()
  );
  if (openDoc?.isDirty === true) {
    const saved = await openDoc.save();
    if (!saved) {
      return undefined;
    }
  }
  return targetUri;
}

export function configuredTestPath(): string {
  const configured =
    vscode.workspace.getConfiguration("sky-starlark").get<string>("test.path") ?? "";
  return configured || TEST_BINARY_NAME;
}
