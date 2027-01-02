import type * as vscode from "vscode";
import { findTestFunctions, type TestFunctionSpan } from "./logic";
import { testPrefix } from "./testPrefix";

const cached = new WeakMap<
  vscode.TextDocument,
  { version: number; prefix: string; tests: readonly TestFunctionSpan[] }
>();

/** Share the latest scan across CodeLens and Testing. Reopening a URI creates a new document. */
export function documentTests(document: vscode.TextDocument): readonly TestFunctionSpan[] {
  const prefix = testPrefix(document.uri);
  const entry = cached.get(document);
  if (entry?.version === document.version && entry.prefix === prefix) {
    return entry.tests;
  }
  const tests = findTestFunctions(document.getText(), prefix);
  cached.set(document, { version: document.version, prefix, tests });
  return tests;
}
