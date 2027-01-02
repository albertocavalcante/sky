import * as vscode from "vscode";

export function configuredTestPath(): string {
  const configured =
    vscode.workspace.getConfiguration("sky-starlark").get<string>("test.path") ?? "";
  return configured || "skytest";
}

// Never inherit a suite's coverage output for an editor selection. The CLI
// can remove the old report even if the selected test fails or is cancelled.
export function skytestArgs(selectors: string[], profile?: string): string[] {
  if (profile === undefined) {
    return ["-coverage=false", ...selectors];
  }
  if (profile.length === 0) {
    throw new Error("Missing editor coverage path.");
  }
  return ["-coverage", `-coverprofile=${profile}`, ...selectors];
}
