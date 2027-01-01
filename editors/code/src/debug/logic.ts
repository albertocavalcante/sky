export const DEBUG_TYPE = "sky-starlark";

export interface StarlarkDebugConfig {
  type: string;
  name: string;
  request: string;
  program?: string;
  cwd?: string;
  mode?: "run" | "test";
  testName?: string;
  stubs?: string[];
  preludes?: string[];
  useTestConfig?: boolean;
  backend?: "skydap" | "buck2";
  buck2Args?: string[];
  guardLogpoints?: boolean;
  host?: string;
  port?: number;
  debugServer?: number;
  stopOnEntry?: boolean;
  recursion?: boolean;
  [key: string]: unknown;
}

export interface TestFunctionSpan {
  name: string;
  line: number; // 0-indexed line number for VS Code Range
  hasParams: boolean;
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

interface TokenSpan {
  kind: "ident" | "dot" | "lbracket" | "rbracket" | "int" | "string" | "other";
  start: number;
  end: number;
  text: string;
}

/**
 * Extracts a strictly side-effect-free Starlark hover expression around column
 * `col` on a single line (identifiers, dotted attributes, and subscripts with
 * literal or safe-path keys — never calls, operators, strings, or comments).
 */
export function extractEvaluatableRange(
  line: string,
  col: number
): { start: number; end: number; expression: string } | undefined {
  if (col < 0 || col >= line.length) {
    return undefined;
  }

  const tokens = tokenizeLine(line);
  // Find the token under `col` (strings and comments are skipped or rejected).
  let targetIdx = -1;
  for (let i = 0; i < tokens.length; i++) {
    const tok = tokens[i];
    if (tok !== undefined && col >= tok.start && col < tok.end) {
      targetIdx = i;
      break;
    }
  }
  if (targetIdx < 0) {
    return undefined;
  }

  const target = tokens[targetIdx];
  if (target === undefined || (target.kind !== "ident" && target.kind !== "rbracket")) {
    return undefined;
  }

  // Parse all valid safe member/subscript chains in the token stream and return
  // the shortest prefix chain whose end matches the hovered token.
  let pos = 0;
  while (pos < tokens.length) {
    const startTok = tokens[pos];
    if (
      startTok?.kind !== "ident" ||
      STARLARK_KEYWORDS.has(startTok.text) ||
      tokens[pos - 1]?.kind === "dot"
    ) {
      pos++;
      continue;
    }
    const chainStart = startTok.start;
    if (pos === targetIdx) {
      return { start: chainStart, end: startTok.end, expression: startTok.text };
    }
    let cur = pos + 1;
    while (cur < tokens.length) {
      const next = tokens[cur];
      if (next?.kind === "dot") {
        const attr = tokens[cur + 1];
        if (attr?.kind !== "ident") {
          break;
        }
        cur += 2;
        if (cur - 1 === targetIdx) {
          return {
            start: chainStart,
            end: attr.end,
            expression: line.slice(chainStart, attr.end),
          };
        }
        continue;
      }
      if (next?.kind === "lbracket") {
        const after = parseSafeSubscript(tokens, cur);
        if (after === undefined) {
          break;
        }
        const closeTok = tokens[after - 1];
        if (closeTok !== undefined && targetIdx >= cur && targetIdx <= after - 1) {
          // If cursor is on an inner identifier inside `[idx]`, evaluate `idx`;
          // if on `]`, evaluate the full subscripted expression.
          if (targetIdx === after - 1) {
            return {
              start: chainStart,
              end: closeTok.end,
              expression: line.slice(chainStart, closeTok.end),
            };
          }
          // Continue scanning inner tokens so hovering `idx` resolves `idx` cleanly.
          break;
        }
        cur = after;
        continue;
      }
      break;
    }
    pos++;
  }

  return undefined;
}

/** Parses `[ safeKey ]` starting at `lbracket` and returns the index past `]`. */
function parseSafeSubscript(tokens: readonly TokenSpan[], startIdx: number): number | undefined {
  let i = startIdx + 1;
  const first = tokens[i];
  if (first === undefined) {
    return undefined;
  }
  if (first.kind === "int" || first.kind === "string") {
    i++;
  } else if (first.kind === "ident" && !STARLARK_KEYWORDS.has(first.text)) {
    i++;
    while (i < tokens.length) {
      if (tokens[i]?.kind === "dot" && tokens[i + 1]?.kind === "ident") {
        i += 2;
      } else if (tokens[i]?.kind === "lbracket") {
        const nested = parseSafeSubscript(tokens, i);
        if (nested === undefined) {
          return undefined;
        }
        i = nested;
      } else {
        break;
      }
    }
  } else {
    return undefined;
  }
  if (tokens[i]?.kind !== "rbracket") {
    return undefined;
  }
  return i + 1;
}

function tokenizeLine(line: string): TokenSpan[] {
  const out: TokenSpan[] = [];
  let i = 0;
  while (i < line.length) {
    const ch = line[i] ?? "";
    if (ch === " " || ch === "\t") {
      i++;
      continue;
    }
    if (ch === "#") {
      break;
    }
    if (ch === '"' || ch === "'") {
      const start = i;
      const quote = ch;
      i++;
      let closed = false;
      while (i < line.length) {
        if (line[i] === "\\") {
          i += 2;
          continue;
        }
        if (line[i] === quote) {
          i++;
          closed = true;
          break;
        }
        i++;
      }
      if (!closed) {
        break;
      }
      out.push({ kind: "string", start, end: i, text: line.slice(start, i) });
      continue;
    }
    if (/[A-Za-z_]/u.test(ch)) {
      const start = i;
      i++;
      while (i < line.length && /[A-Za-z0-9_]/u.test(line[i] ?? "")) {
        i++;
      }
      out.push({ kind: "ident", start, end: i, text: line.slice(start, i) });
      continue;
    }
    if (/[0-9]/u.test(ch) || (ch === "-" && /[0-9]/u.test(line[i + 1] ?? ""))) {
      const start = i;
      i++;
      while (i < line.length && /[0-9]/u.test(line[i] ?? "")) {
        i++;
      }
      out.push({ kind: "int", start, end: i, text: line.slice(start, i) });
      continue;
    }
    if (ch === ".") {
      out.push({ kind: "dot", start: i, end: i + 1, text: ch });
    } else if (ch === "[") {
      out.push({ kind: "lbracket", start: i, end: i + 1, text: ch });
    } else if (ch === "]") {
      out.push({ kind: "rbracket", start: i, end: i + 1, text: ch });
    } else {
      out.push({ kind: "other", start: i, end: i + 1, text: ch });
    }
    i++;
  }
  return out;
}

/** Returns true when a Starlark file follows skytest naming conventions. */
export function isStarlarkTestFile(filePath: string): boolean {
  const base = filePath.split(/[/\\]/u).pop() ?? "";
  return base.endsWith("_test.star") || (base.startsWith("test_") && base.endsWith(".star"));
}

/**
 * Finds top-level `def test_...(` declarations in a Starlark source file,
 * ignoring comments, indented nested defs, and triple-quoted string literals.
 */
export function findTestFunctions(text: string): TestFunctionSpan[] {
  const results: TestFunctionSpan[] = [];
  const lines = text.split(/\r?\n/u);
  let tripleQuote: '"""' | "'''" | undefined;

  for (let lineIdx = 0; lineIdx < lines.length; lineIdx++) {
    const line = lines[lineIdx] ?? "";
    if (tripleQuote === undefined) {
      const match = /^def\s+(test_[A-Za-z0-9_]*)\s*\(/u.exec(line);
      if (match?.[1] !== undefined) {
        results.push({
          name: match[1],
          line: lineIdx,
          hasParams: signatureHasParams(lines, lineIdx, match[0].length),
        });
      }
    }
    tripleQuote = advanceTripleQuoteState(line, tripleQuote);
  }
  return results;
}

/**
 * Scans a `def test_...(` signature across one or more lines (skipping comments)
 * to determine whether any parameter tokens appear before the matching `)`.
 * Unclosed signatures conservatively return true so Debug Test is omitted.
 */
function signatureHasParams(
  lines: readonly string[],
  startLine: number,
  openParenEndCol: number
): boolean {
  let depth = 1;
  let sawParamContent = false;
  for (let ln = startLine; ln < lines.length; ln++) {
    const line = lines[ln] ?? "";
    let i = ln === startLine ? openParenEndCol : 0;
    while (i < line.length) {
      const ch = line[i] ?? "";
      if (ch === "#") {
        break;
      }
      if (ch === " " || ch === "\t") {
        i++;
        continue;
      }
      if (ch === "(") {
        depth++;
        sawParamContent = true;
        i++;
        continue;
      }
      if (ch === ")") {
        depth--;
        if (depth === 0) {
          return sawParamContent;
        }
        i++;
        continue;
      }
      sawParamContent = true;
      i++;
    }
  }
  return true;
}

function advanceTripleQuoteState(
  line: string,
  active: '"""' | "'''" | undefined
): '"""' | "'''" | undefined {
  let state = active;
  let i = 0;
  while (i < line.length) {
    if (state !== undefined) {
      if (line[i] === "\\") {
        i += 2;
        continue;
      }
      if (line.startsWith(state, i)) {
        state = undefined;
        i += 3;
        continue;
      }
      i++;
      continue;
    }

    const ch = line[i];
    if (ch === "#") {
      break;
    }
    if (line.startsWith('"""', i)) {
      state = '"""';
      i += 3;
      continue;
    }
    if (line.startsWith("'''", i)) {
      state = "'''";
      i += 3;
      continue;
    }
    if (ch === '"' || ch === "'") {
      const quote = ch;
      i++;
      while (i < line.length) {
        if (line[i] === "\\") {
          i += 2;
          continue;
        }
        if (line[i] === quote) {
          i++;
          break;
        }
        i++;
      }
      continue;
    }
    i++;
  }
  return state;
}

/** Rejects a guard that cannot be applied by the spawned Buck2 adapter. */
export function validateGuardConfiguration(cfg: StarlarkDebugConfig): void {
  if (cfg.guardLogpoints !== undefined && typeof cfg.guardLogpoints !== "boolean") {
    throw new Error("guardLogpoints must be true or false.");
  }
  if (
    cfg.guardLogpoints === true &&
    (cfg.request !== "attach" ||
      (cfg.backend ?? "buck2") !== "buck2" ||
      cfg.port !== undefined ||
      cfg.debugServer !== undefined)
  ) {
    throw new Error(
      "guardLogpoints requires a Buck2 attach using a locally spawned adapter. Remove port and debugServer or disable guardLogpoints."
    );
  }
}

/** Builds CLI arguments passed to skydap based on the launch/attach configuration. */
export function buildAdapterArgs(cfg: StarlarkDebugConfig, buck2Path: string): string[] {
  validateGuardConfiguration(cfg);
  if (cfg.request === "attach" && (cfg.backend ?? "buck2") === "buck2") {
    const args = ["--attach-buck2"];
    if (cfg.guardLogpoints === true) {
      args.push("--guard-buck2-logpoints");
    }
    if (buck2Path.trim() !== "") {
      args.push(`--buck2=${buck2Path.trim()}`);
    }
    if (typeof cfg.cwd === "string" && cfg.cwd.trim() !== "") {
      args.push(`--buck2-cwd=${cfg.cwd.trim()}`);
    }
    if (Array.isArray(cfg.buck2Args) && cfg.buck2Args.length > 0) {
      // Preserve every string argument in position, including intentional empty strings.
      const extra = cfg.buck2Args.filter((a): a is string => typeof a === "string");
      if (extra.length > 0) {
        args.push("--", ...extra);
      }
    }
    return args;
  }
  return [];
}

/** Resolves default launch/attach settings so F5 works without launch.json. */
export function resolveLaunchConfiguration(
  config: StarlarkDebugConfig,
  activeFile?: string,
  workspaceFolder?: string
): StarlarkDebugConfig | undefined {
  const request = config.request || "launch";
  const resolved: StarlarkDebugConfig = {
    ...config,
    type: config.type || DEBUG_TYPE,
    name: config.name || (request === "attach" ? "Attach to Starlark" : "Launch Starlark File"),
    request,
  };

  if ((resolved.cwd === undefined || resolved.cwd === "") && workspaceFolder !== undefined) {
    resolved.cwd = workspaceFolder;
  }

  if (request === "attach") {
    resolved.backend ??= "buck2";
    return resolved;
  }

  if (resolved.program === undefined || resolved.program === "") {
    if (activeFile === undefined || activeFile === "") {
      return undefined;
    }
    resolved.program = activeFile;
  }
  return resolved;
}
