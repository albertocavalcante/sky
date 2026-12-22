import { describe, expect, it, vi } from "vitest";
import { findExecutableOnPath, runLookup } from "./pathLookup";

describe("findExecutableOnPath", () => {
  it("uses where.exe on Windows and takes the first result", async () => {
    const run = vi.fn().mockResolvedValue("C:\\tools\\skyls.exe\r\nC:\\other\\skyls.exe\r\n");
    await expect(findExecutableOnPath("skyls", "win32", run)).resolves.toBe("C:\\tools\\skyls.exe");
    expect(run).toHaveBeenCalledWith("where", ["skyls"]);
  });

  it("uses which on Unix and returns undefined when missing", async () => {
    const run = vi.fn().mockRejectedValue(new Error("not found"));
    await expect(findExecutableOnPath("skyls", "linux", run)).resolves.toBeUndefined();
    expect(run).toHaveBeenCalledWith("which", ["skyls"]);
  });

  it("kills a lookup that does not finish in time", async () => {
    const script = "process.on('SIGTERM', () => {}); setInterval(() => {}, 1000)";
    await expect(runLookup(process.execPath, ["-e", script], 200)).rejects.toMatchObject({
      killed: true,
      signal: "SIGKILL",
    });
  });
});
