import { type ChildProcess, execFile, spawn } from "node:child_process";
import { homedir } from "node:os";

/** How long the server gets to exit before the next, harsher step. */
const EXIT_GRACE_MS = 1_000;

function hasExited(child: ChildProcess): boolean {
  return child.pid === undefined || child.exitCode !== null || child.signalCode !== null;
}

/** Wait for the process to exit, but no longer than `ms`. */
async function waitForExit(child: ChildProcess, ms: number): Promise<void> {
  if (hasExited(child)) {
    return;
  }
  await new Promise<void>((resolve) => {
    const done = (): void => {
      clearTimeout(timer);
      child.removeListener("exit", done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    child.once("exit", done);
  });
}

/** Stop the process for good: SIGTERM, then SIGKILL (taskkill on Windows). */
async function terminate(child: ChildProcess): Promise<void> {
  // A wrapper script's child inherits these pipes and sees end of file.
  child.stdin?.destroy();
  child.stdout?.destroy();
  child.stderr?.destroy();
  if (hasExited(child)) {
    return;
  }
  if (process.platform === "win32") {
    execFile("taskkill", ["/T", "/F", "/PID", String(child.pid)], { windowsHide: true }, () => {
      if (!hasExited(child)) {
        child.kill();
      }
    });
  } else {
    child.kill("SIGTERM");
    await waitForExit(child, EXIT_GRACE_MS);
    if (!hasExited(child)) {
      child.kill("SIGKILL");
    }
  }
  await waitForExit(child, EXIT_GRACE_MS);
}

/**
 * Owns the server's process. vscode-languageclient cannot stop a client that
 * is still starting, so the extension has to be able to kill it.
 */
export class ServerProcess {
  private child: ChildProcess | undefined;
  private _killed = false;
  private _exit: string | undefined;

  constructor(
    private readonly command: string,
    private readonly args: string[],
    private readonly log: (message: string) => void
  ) {}

  /** Also true if the process could not be started. No further one is started. */
  get killed(): boolean {
    return this._killed;
  }

  /** How the last process ended, if it has. */
  get exit(): string | undefined {
    return this._exit;
  }

  /** Start the process; also called when the client restarts a crashed server. */
  async spawn(): Promise<ChildProcess> {
    if (this.child !== undefined) {
      await terminate(this.child);
    }
    if (this._killed) {
      throw new Error("Language server was stopped");
    }
    // Not the workspace folder: opening one must not affect what the server loads.
    let child: ChildProcess;
    try {
      child = spawn(this.command, this.args, {
        cwd: homedir(),
        stdio: "pipe",
        windowsHide: true,
      });
    } catch (error) {
      // Some failures, such as a file that is not a program, are thrown here.
      this._killed = true;
      throw error;
    }
    this.child = child;
    this._exit = undefined;
    child.once("exit", (code, signal) => {
      this._exit = signal ?? `exit code ${String(code)}`;
      // After kill() a signal is ours, but an exit code can still explain a failure.
      if (code !== 0 && (code !== null || !this._killed)) {
        this.log(`Language server process ended: ${this._exit}`);
      }
    });
    await new Promise<void>((resolve, reject) => {
      child.once("spawn", resolve);
      // Stays registered: a later error must not become an uncaught exception.
      child.on("error", (error) => {
        this.log(`Language server process error: ${error.message}`);
        if (child.pid === undefined) {
          this._killed = true;
        }
        reject(error);
      });
    });
    return child;
  }

  /** Give the server time to exit by itself after a clean shutdown. */
  async waitForExit(): Promise<void> {
    if (this.child !== undefined) {
      await waitForExit(this.child, EXIT_GRACE_MS);
    }
  }

  async kill(): Promise<void> {
    this._killed = true;
    if (this.child !== undefined) {
      await terminate(this.child);
    }
  }
}
