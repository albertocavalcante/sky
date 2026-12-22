import { execFile } from "node:child_process";
import { promisify } from "node:util";

type LookupCommand = (command: string, args: string[]) => Promise<string>;

const LOOKUP_TIMEOUT_MS = 5_000;

const execFileAsync = promisify(execFile);

export const runLookup = async (
  command: string,
  args: string[],
  timeout = LOOKUP_TIMEOUT_MS
): Promise<string> => {
  const { stdout } = await execFileAsync(command, args, {
    encoding: "utf-8",
    timeout,
    killSignal: "SIGKILL",
    windowsHide: true,
  });
  return stdout;
};

/** Asynchronous because a blocking call would freeze every extension sharing the host. */
export async function findExecutableOnPath(
  name: string,
  platform: NodeJS.Platform = process.platform,
  run: LookupCommand = runLookup
): Promise<string | undefined> {
  try {
    const output = await run(platform === "win32" ? "where" : "which", [name]);
    return output.split(/\r?\n/u).find((line) => line.length > 0);
  } catch {
    return undefined;
  }
}
