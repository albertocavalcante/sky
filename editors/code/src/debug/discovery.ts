import type * as vscode from "vscode";
import { findTestFunctions, type TestFunctionSpan } from "./logic";

const cached = new WeakMap<
  vscode.TextDocument,
  { version: number; tests: readonly TestFunctionSpan[] }
>();

/** Share the latest scan across CodeLens and Testing. Reopening a URI creates a new document. */
export function documentTests(document: vscode.TextDocument): readonly TestFunctionSpan[] {
  const entry = cached.get(document);
  if (entry?.version === document.version) {
    return entry.tests;
  }
  const tests = findTestFunctions(document.getText());
  cached.set(document, { version: document.version, tests });
  return tests;
}
