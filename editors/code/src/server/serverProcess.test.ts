import { once } from "node:events";
import { describe, expect, it } from "vitest";
import { ServerProcess } from "./serverProcess";

const STUBBORN = `
  process.on("SIGTERM", () => {});
  setInterval(() => {}, 1000);
  console.log("ready");
`;

describe.skipIf(process.platform === "win32")("ServerProcess", () => {
  it("ends the previous process before it starts another", async () => {
    const server = new ServerProcess(process.execPath, ["-e", STUBBORN], () => undefined);
    const first = await server.spawn();
    if (first.stdout !== null) {
      await once(first.stdout, "data");
    }
    const second = await server.spawn();
    expect(first.signalCode).toBe("SIGKILL");
    await server.kill();
    expect(second.signalCode).not.toBeNull();
  });

  it("starts nothing if it is killed while the previous process ends", async () => {
    const server = new ServerProcess(process.execPath, ["-e", STUBBORN], () => undefined);
    const first = await server.spawn();
    if (first.stdout !== null) {
      await once(first.stdout, "data");
    }
    const second = server.spawn();
    const rejected = expect(second).rejects.toThrow("Language server was stopped");
    await server.kill();
    await rejected;
    expect(first.signalCode).toBe("SIGKILL");
  });
});
