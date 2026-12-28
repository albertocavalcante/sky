/** Prevents deferred reports from using an output channel after extension disposal. */
export class ReportGuard {
  private disposed = false;

  constructor(private readonly write: (message: string) => void) {}

  report(message: string): void {
    if (!this.disposed) {
      this.write(message);
    }
  }

  dispose(): void {
    this.disposed = true;
  }
}

export interface AdapterLifecycleOptions {
  /** False for server-backed sessions (`DebugAdapterServer`) that never fire `onExit`. */
  expectExit?: boolean;
}

/** Classifies VS Code's generic stdout-close error using this session's lifecycle. */
export class AdapterLifecycle {
  private closing = false;
  private exitResult:
    { code: number | undefined; signal: string | null | undefined; closing: boolean } | undefined;
  private pending: ReturnType<typeof setTimeout> | undefined;
  private closingAtError = false;
  private readonly expectExit: boolean;

  constructor(
    private readonly report: (message: string) => void,
    options?: AdapterLifecycleOptions
  ) {
    this.expectExit = options?.expectExit ?? true;
  }

  received(message: unknown): void {
    if (isMessage(message, "request", "command", "disconnect")) {
      this.closing = true;
    }
  }

  sent(message: unknown): void {
    if (isMessage(message, "event", "event", "terminated")) {
      this.closing = true;
    }
  }

  error(error: Error): void {
    if (error.message !== "read error") {
      this.report(error.message);
      return;
    }
    if (!this.expectExit) {
      if (!this.closing) {
        this.report("read error");
      }
      return;
    }
    if (this.exitResult !== undefined) {
      this.reportReadErrorUnlessClean(this.exitResult.closing);
      return;
    }
    if (this.pending !== undefined) {
      return;
    }
    this.closingAtError = this.closing;
    // VS Code can report stdout close before the process exit callback.
    this.pending = setTimeout(() => {
      this.pending = undefined;
      this.report("read error");
    }, 2000);
  }

  exit(code: number | undefined, signal: string | null | undefined): void {
    this.exitResult = { code, signal, closing: this.closing };
    if (this.pending !== undefined) {
      clearTimeout(this.pending);
      this.pending = undefined;
      this.reportReadErrorUnlessClean(this.closingAtError);
    }
  }

  private reportReadErrorUnlessClean(closing: boolean): void {
    if (
      !closing ||
      this.exitResult?.code !== 0 ||
      (this.exitResult.signal !== null && this.exitResult.signal !== undefined)
    ) {
      this.report("read error");
    }
  }
}

function isMessage(message: unknown, type: string, key: string, value: string): boolean {
  if (typeof message !== "object" || message === null) {
    return false;
  }
  const fields = message as Record<string, unknown>;
  return fields["type"] === type && fields[key] === value;
}
