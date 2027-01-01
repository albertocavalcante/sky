import * as vscode from "vscode";
import type { ExtensionContext } from "../context";
import { isExpiredTestLaunch } from "./testDebug";
import { registerTestCodeLens } from "./codelens";
import { AdapterLifecycle, ReportGuard } from "./lifecycle";
import {
  buildAdapterArgs,
  DEBUG_TYPE,
  extractEvaluatableRange,
  resolveLaunchConfiguration,
  validateGuardConfiguration,
  type StarlarkDebugConfig,
} from "./logic";

const DEBUGGER_BINARY_NAME = "skydap";

/** Registers DAP adapter factory, trace tracker, hover evaluator, and debug command. */
export function registerDebugger(ctx: ExtensionContext): void {
  const configProvider: vscode.DebugConfigurationProvider = {
    resolveDebugConfiguration(
      folder: vscode.WorkspaceFolder | undefined,
      config: vscode.DebugConfiguration
    ): vscode.ProviderResult<vscode.DebugConfiguration> {
      const editor = vscode.window.activeTextEditor;
      const activeFile =
        editor?.document.languageId === "starlark" ? editor.document.uri.fsPath : undefined;
      return resolveLaunchConfiguration(config, activeFile, folder?.uri.fsPath);
    },
    // VS Code can handle debugServer without calling our descriptor factory.
    resolveDebugConfigurationWithSubstitutedVariables(_folder, config) {
      try {
        validateGuardConfiguration(config);
        return config;
      } catch (error) {
        // Return null so VS Code opens the offending launch configuration.
        // A thrown error would open a fixed-width modal at high zoom.
        void vscode.window.showErrorMessage(
          error instanceof Error ? error.message : "Check guardLogpoints in launch.json."
        );
        return null;
      }
    },
  };

  const descriptorFactory: vscode.DebugAdapterDescriptorFactory = {
    createDebugAdapterDescriptor(
      session: vscode.DebugSession
    ): vscode.ProviderResult<vscode.DebugAdapterDescriptor> {
      if (isExpiredTestLaunch(session.configuration)) {
        throw new vscode.CancellationError();
      }
      const cfg = session.configuration as StarlarkDebugConfig;
      validateGuardConfiguration(cfg);
      if (typeof cfg.port === "number" && cfg.port > 0) {
        const host = cfg.host ?? "127.0.0.1";
        ctx.outputChannel.info(`Connecting to Starlark DAP server at ${host}:${String(cfg.port)}`);
        return new vscode.DebugAdapterServer(cfg.port, host);
      }
      const command = configuredDebuggerPath() || DEBUGGER_BINARY_NAME;
      const args = buildAdapterArgs(cfg, configuredBuck2Path());
      const modeLabel =
        cfg.request === "attach" ? `attach (${cfg.backend ?? "buck2"})` : (cfg.mode ?? "run");
      ctx.outputChannel.info(`Launching Starlark DAP adapter: ${command} [${modeLabel}]`);
      return new vscode.DebugAdapterExecutable(command, args);
    },
  };

  const reportGuard = new ReportGuard((message) => {
    ctx.outputChannel.error(`DAP adapter error: ${message}`);
  });
  ctx.registerDisposable(
    new vscode.Disposable(() => {
      reportGuard.dispose();
    })
  );

  const trackerFactory: vscode.DebugAdapterTrackerFactory = {
    createDebugAdapterTracker(session: vscode.DebugSession): vscode.DebugAdapterTracker {
      const cfg = session.configuration as StarlarkDebugConfig;
      const expectExit = !(typeof cfg.port === "number" && cfg.port > 0);
      const lifecycle = new AdapterLifecycle(
        (message) => {
          reportGuard.report(message);
        },
        { expectExit }
      );
      return {
        onWillStartSession: (): void => {
          ctx.outputChannel.debug(`DAP session starting: ${session.id}`);
        },
        onWillReceiveMessage: (message: unknown): void => {
          lifecycle.received(message);
          ctx.outputChannel.trace(`dap -> ${JSON.stringify(message)}`);
        },
        onDidSendMessage: (message: unknown): void => {
          lifecycle.sent(message);
          ctx.outputChannel.trace(`dap <- ${JSON.stringify(message)}`);
        },
        onError: (error: Error): void => {
          lifecycle.error(error);
        },
        onExit: (code: number | undefined, signal: string | undefined): void => {
          lifecycle.exit(code, signal);
          ctx.outputChannel.debug(
            `DAP adapter exited (code=${String(code ?? "none")}, signal=${signal ?? "none"})`
          );
        },
      };
    },
  };

  const evalProvider: vscode.EvaluatableExpressionProvider = {
    provideEvaluatableExpression(
      document: vscode.TextDocument,
      position: vscode.Position
    ): vscode.ProviderResult<vscode.EvaluatableExpression> {
      const lineText = document.lineAt(position.line).text;
      const match = extractEvaluatableRange(lineText, position.character);
      if (match === undefined) {
        return undefined;
      }
      const range = new vscode.Range(position.line, match.start, position.line, match.end);
      return new vscode.EvaluatableExpression(range, match.expression);
    },
  };

  ctx.registerDisposable(
    vscode.debug.registerDebugConfigurationProvider(DEBUG_TYPE, configProvider)
  );
  ctx.registerDisposable(
    vscode.debug.registerDebugAdapterDescriptorFactory(DEBUG_TYPE, descriptorFactory)
  );
  ctx.registerDisposable(
    vscode.debug.registerDebugAdapterTrackerFactory(DEBUG_TYPE, trackerFactory)
  );
  ctx.registerDisposable(
    vscode.languages.registerEvaluatableExpressionProvider({ language: "starlark" }, evalProvider)
  );

  ctx.registerCommand("sky-starlark.debugCurrentFile", async () => {
    const editor = vscode.window.activeTextEditor;
    if (editor?.document.languageId !== "starlark") {
      void vscode.window.showWarningMessage("Open a Starlark file to start debugging.");
      return;
    }
    const folder = vscode.workspace.getWorkspaceFolder(editor.document.uri);
    const started = await vscode.debug.startDebugging(folder, {
      type: DEBUG_TYPE,
      name: `Debug ${editor.document.fileName}`,
      request: "launch",
      program: editor.document.uri.fsPath,
      cwd: folder?.uri.fsPath,
    });
    if (started) {
      await vscode.commands.executeCommand("workbench.view.debug");
    }
  });

  registerTestCodeLens(ctx);
}

function configuredDebuggerPath(): string {
  return vscode.workspace.getConfiguration("sky-starlark").get<string>("debugger.path") ?? "";
}

function configuredBuck2Path(): string {
  return vscode.workspace.getConfiguration("sky-starlark").get<string>("buck2.path") ?? "";
}
