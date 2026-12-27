export const DEBUG_TYPE = "sky-starlark";

export interface StarlarkDebugConfig {
  type: string;
  name: string;
  request: string;
  program?: string;
  cwd?: string;
  host?: string;
  port?: number;
  stopOnEntry?: boolean;
  recursion?: boolean;
  [key: string]: unknown;
}

const STARLARK_KEYWORDS = new Set([
  "and",
  "break",
  "continue",
  "def",
  "elif",
  "else",
  "for",
  "if",
  "in",
  "lambda",
  "load",
  "not",
  "or",
  "pass",
  "return",
]);

/**
 * Extracts a dotted/subscripted Starlark expression around character offset `col`
 * on a single line (e.g. `ctx.attr.deps[0]`), returning its [start, end) offsets
 * or `undefined` when the cursor is not on an evaluatable identifier.
 */
export function extractEvaluatableRange(
  line: string,
  col: number
): { start: number; end: number; expression: string } | undefined {
  if (col < 0 || col >= line.length) {
    return undefined;
  }
  const commentIdx = findCommentStart(line);
  if (commentIdx >= 0 && col >= commentIdx) {
    return undefined;
  }

  if (!isIdentOrBracket(line[col] ?? "")) {
    return undefined;
  }

  let end = col;
  while (end < line.length && isIdentChar(line[end] ?? "")) {
    end++;
  }
  if (line[col] === "]") {
    end = col + 1;
  }

  let start = col;
  let bracketDepth = 0;
  while (start > 0) {
    const ch = line[start - 1] ?? "";
    if (ch === "]") {
      bracketDepth++;
      start--;
      continue;
    }
    if (ch === "[") {
      if (bracketDepth > 0) {
        bracketDepth--;
        start--;
        continue;
      }
      break;
    }
    if (bracketDepth > 0) {
      start--;
      continue;
    }
    if (isIdentChar(ch) || ch === ".") {
      start--;
      continue;
    }
    break;
  }

  const expr = line.slice(start, end).trim();
  if (expr === "" || expr.startsWith(".") || expr.endsWith(".") || STARLARK_KEYWORDS.has(expr)) {
    return undefined;
  }
  return { start, end, expression: expr };
}

/** Resolves default launch settings so pressing F5 on a Starlark file works without launch.json. */
export function resolveLaunchConfiguration(
  config: StarlarkDebugConfig,
  activeFile?: string,
  workspaceFolder?: string
): StarlarkDebugConfig | undefined {
  const resolved: StarlarkDebugConfig = {
    ...config,
    type: config.type || DEBUG_TYPE,
    name: config.name || "Launch Starlark File",
    request: config.request || "launch",
  };

  if (resolved.program === undefined || resolved.program === "") {
    if (activeFile === undefined || activeFile === "") {
      return undefined;
    }
    resolved.program = activeFile;
  }
  if ((resolved.cwd === undefined || resolved.cwd === "") && workspaceFolder !== undefined) {
    resolved.cwd = workspaceFolder;
  }
  return resolved;
}

function isIdentChar(ch: string): boolean {
  return /[A-Za-z0-9_]/u.test(ch);
}

function isIdentOrBracket(ch: string): boolean {
  return isIdentChar(ch) || ch === "]";
}

function findCommentStart(line: string): number {
  let quote: string | undefined;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (quote !== undefined) {
      if (ch === "\\") {
        i++;
      } else if (ch === quote) {
        quote = undefined;
      }
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === "#") {
      return i;
    }
  }
  return -1;
}
