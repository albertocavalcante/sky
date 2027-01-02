import * as fs from "node:fs/promises";
import { constants } from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import * as vscode from "vscode";

const MAX_PROFILE_BYTES = 10 * 1024 * 1024;
const MAX_LINES = 1_000_000;
const details = new WeakMap<vscode.FileCoverage, ReadonlyMap<number, number>>();

interface ProfileFile {
  path: string;
  lines: Record<string, number>;
}

function parseProfile(text: string): ProfileFile[] {
  const value: unknown = JSON.parse(text);
  if (
    value === null ||
    typeof value !== "object" ||
    !("schema_version" in value) ||
    value.schema_version !== 2 ||
    !("files" in value) ||
    !Array.isArray(value.files)
  ) {
    throw new Error("Invalid coverage profile.");
  }
  let count = 0;
  return value.files.map((file: unknown): ProfileFile => {
    if (
      file === null ||
      typeof file !== "object" ||
      !("path" in file) ||
      typeof file.path !== "string" ||
      file.path.length === 0 ||
      !("lines" in file) ||
      file.lines === null ||
      typeof file.lines !== "object" ||
      Array.isArray(file.lines)
    ) {
      throw new Error("Invalid coverage profile file.");
    }
    const lines: Record<string, number> = {};
    for (const [line, hits] of Object.entries(file.lines)) {
      const number = Number(line);
      if (
        !/^[1-9]\d*$/.test(line) ||
        !Number.isSafeInteger(number) ||
        number > MAX_LINES ||
        typeof hits !== "number" ||
        !Number.isSafeInteger(hits) ||
        hits < 0 ||
        ++count > MAX_LINES
      ) {
        throw new Error("Invalid coverage profile line.");
      }
      lines[line] = hits;
    }
    return { path: file.path, lines };
  });
}

function inside(root: string, candidate: string): boolean {
  const relative = path.relative(root, candidate);
  return relative !== ".." && !relative.startsWith(`..${path.sep}`) && !path.isAbsolute(relative);
}

export class CoverageRun {
  private readonly changes = new Set<string>();
  private readonly paths = new Set<string>();
  private thresholdMiss = false;

  noteThresholdMiss(): void {
    this.thresholdMiss = true;
  }

  changed(uri: vscode.Uri): void {
    this.changes.add(uri.fsPath);
  }

  private readonly sources: (() => boolean)[] = [];
  private readonly files = new Map<string, Map<number, number>>();

  async collect(
    uri: vscode.Uri,
    cwd: string,
    invoke: (profile: string) => Promise<void>,
    current: () => boolean
  ): Promise<number | undefined> {
    if (!current()) {
      return;
    }
    const directory = await fs.mkdtemp(path.join(os.tmpdir(), "sky-coverage-"));
    try {
      const profile = path.join(directory, "profile.json");
      if (!current()) {
        return;
      }
      // Formatting during save precedes this measurement. Keep changes
      // only if they invalidate a previous contribution to the same run.
      for (const file of this.changes) {
        if (!this.paths.has(file)) {
          this.changes.delete(file);
        }
      }
      await invoke(profile);
      if (!current()) {
        return;
      }
      // A bounded read prevents a runner from exhausting the extension host.
      if (!(await fs.lstat(profile)).isFile()) {
        throw new Error("Invalid coverage profile.");
      }
      const handle = await fs.open(
        profile,
        constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK
      );
      let text: string;
      try {
        const stat = await handle.stat();
        if (!stat.isFile()) {
          throw new Error("Invalid coverage profile.");
        }
        if (stat.size > MAX_PROFILE_BYTES) {
          throw new Error("Coverage profile is too large.");
        }
        const buffer = Buffer.alloc(stat.size + 1);
        let bytesRead = 0;
        while (bytesRead < buffer.length) {
          const result = await handle.read(buffer, bytesRead, buffer.length - bytesRead, bytesRead);
          if (result.bytesRead === 0) {
            break;
          }
          bytesRead += result.bytesRead;
        }
        if (bytesRead > stat.size) {
          throw new Error("Coverage profile changed while reading.");
        }
        text = buffer.toString("utf8", 0, bytesRead);
      } finally {
        await handle.close();
      }
      const profileFiles = parseProfile(text);
      const folder = vscode.workspace.getWorkspaceFolder(uri);
      const originalRoot = path.resolve(folder?.uri.fsPath ?? path.dirname(uri.fsPath));
      const root = await fs.realpath(originalRoot);
      const pending = new Map<string, Map<number, number>>();
      for (const file of profileFiles) {
        if (!current()) {
          return;
        }
        const candidate = path.resolve(cwd, file.path);
        if (!inside(originalRoot, candidate)) {
          continue;
        }
        let actual: string;
        try {
          actual = await fs.realpath(candidate);
        } catch {
          continue;
        }
        if (!inside(root, actual)) {
          continue;
        }
        this.paths.add(candidate);
        this.paths.add(actual);
        const lines = pending.get(actual) ?? new Map<number, number>();
        for (const [line, hits] of Object.entries(file.lines)) {
          const number = Number(line);
          lines.set(number, Math.min(Number.MAX_SAFE_INTEGER, (lines.get(number) ?? 0) + hits));
        }
        pending.set(actual, lines);
      }
      if (!current()) {
        return;
      }
      this.sources.push(current);
      for (const [file, additions] of pending) {
        const lines = this.files.get(file) ?? new Map<number, number>();
        for (const [line, hits] of additions) {
          lines.set(line, Math.min(Number.MAX_SAFE_INTEGER, (lines.get(line) ?? 0) + hits));
        }
        this.files.set(file, lines);
      }
      return profileFiles.reduce((total, file) => total + Object.keys(file.lines).length, 0);
    } finally {
      await fs.rm(directory, { recursive: true, force: true });
    }
  }

  publish(run: vscode.TestRun): void {
    // Files can share hits. Discard the aggregate if one of its inputs changed.
    for (const document of vscode.workspace.textDocuments) {
      if (document.isDirty) {
        this.changed(document.uri);
      }
    }
    if (
      [...this.changes].some((file) => this.paths.has(file)) ||
      !this.sources.every((current) => current())
    ) {
      run.appendOutput("Coverage unavailable because a source file changed. Run again.\r\n");
      return;
    }
    let total = 0;
    let coveredTotal = 0;
    for (const [file, lines] of this.files) {
      const covered = [...lines.values()].filter((hits) => hits > 0).length;
      total += lines.size;
      coveredTotal += covered;
      const coverage = new vscode.FileCoverage(
        vscode.Uri.file(file),
        new vscode.TestCoverageCount(covered, lines.size)
      );
      details.set(coverage, lines);
      run.addCoverage(coverage);
    }
    if (this.thresholdMiss) {
      run.appendOutput(
        `Coverage for selected tests, displayed workspace files: ${String(coveredTotal)}/${String(total)} lines covered. This is not a suite threshold result.\r\n`
      );
    }
  }
}

export function loadDetailedCoverage(
  _run: vscode.TestRun,
  coverage: vscode.FileCoverage,
  token: vscode.CancellationToken
): vscode.StatementCoverage[] {
  if (token.isCancellationRequested) {
    return [];
  }
  return [...(details.get(coverage) ?? [])]
    .sort(([a], [b]) => a - b)
    .map(([line, hits]) => new vscode.StatementCoverage(hits, new vscode.Position(line - 1, 0)));
}
