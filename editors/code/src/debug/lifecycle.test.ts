import { describe, expect, it, vi } from "vitest";
import { AdapterLifecycle, ReportGuard } from "./lifecycle";

describe("adapter lifecycle", () => {
  it.each(["error first", "exit first"])("ignores normal stdout close, %s", (order) => {
    const report = vi.fn();
    const tracker = new AdapterLifecycle(report);
    tracker.sent({ type: "event", event: "terminated" });
    tracker.received({ type: "request", command: "disconnect" });
    if (order === "error first") {
      tracker.error(new Error("read error"));
      tracker.exit(0, undefined);
    } else {
      tracker.exit(0, undefined);
      tracker.error(new Error("read error"));
    }
    expect(report).not.toHaveBeenCalled();
  });

  it.each([
    [1, undefined],
    [undefined, "SIGKILL"],
    [0, undefined],
  ] as const)("reports read errors after unexpected exit (%s, %s)", (code, signal) => {
    const report = vi.fn();
    const tracker = new AdapterLifecycle(report);
    tracker.error(new Error("read error"));
    tracker.exit(code, signal);
    expect(report).toHaveBeenCalledWith("read error");
  });

  it("reports unrelated errors even after a normal termination", () => {
    const report = vi.fn();
    const tracker = new AdapterLifecycle(report);
    tracker.sent({ type: "event", event: "terminated" });
    tracker.exit(0, undefined);
    tracker.error(new Error("broken pipe"));
    expect(report).toHaveBeenCalledWith("broken pipe");
  });

  it("reports an unresolved read error when no exit arrives", () => {
    vi.useFakeTimers();
    try {
      const report = vi.fn();
      const tracker = new AdapterLifecycle(report);
      tracker.error(new Error("read error"));
      vi.runAllTimers();
      expect(report).toHaveBeenCalledWith("read error");
    } finally {
      vi.useRealTimers();
    }
  });
  it.each(["disconnect", "terminated"])("accepts %s alone in either callback order", (marker) => {
    for (const errorFirst of [true, false]) {
      const report = vi.fn();
      const tracker = new AdapterLifecycle(report);
      if (marker === "disconnect") {
        tracker.received({ type: "request", command: "disconnect" });
      } else {
        tracker.sent({ type: "event", event: "terminated" });
      }
      if (errorFirst) {
        tracker.error(new Error("read error"));
        tracker.exit(0, null);
      } else {
        tracker.exit(0, null);
        tracker.error(new Error("read error"));
      }
      expect(report).not.toHaveBeenCalled();
    }
  });

  it("reports a crash after disconnect", () => {
    const report = vi.fn();
    const tracker = new AdapterLifecycle(report);
    tracker.received({ type: "request", command: "disconnect" });
    tracker.error(new Error("read error"));
    tracker.exit(1, undefined);
    expect(report).toHaveBeenCalledWith("read error");
  });

  it("does not hide a failure when disconnect arrives after the error", () => {
    const report = vi.fn();
    const tracker = new AdapterLifecycle(report);
    tracker.error(new Error("read error"));
    tracker.received({ type: "request", command: "disconnect" });
    tracker.exit(0, null);
    expect(report).toHaveBeenCalledWith("read error");
  });

  it("does not extend the deadline on repeated errors", () => {
    vi.useFakeTimers();
    try {
      const report = vi.fn();
      const tracker = new AdapterLifecycle(report);
      tracker.error(new Error("read error"));
      vi.advanceTimersByTime(1500);
      tracker.error(new Error("read error"));
      vi.advanceTimersByTime(500);
      expect(report).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });
  it("does not report a pending error after extension disposal", () => {
    vi.useFakeTimers();
    try {
      const report = vi.fn(() => {
        throw new Error("output disposed");
      });
      const guard = new ReportGuard(report);
      const tracker = new AdapterLifecycle((message) => {
        guard.report(message);
      });
      tracker.error(new Error("read error"));
      guard.dispose();
      expect(() => {
        vi.runAllTimers();
      }).not.toThrow();
      expect(report).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it.each(["disconnect", "terminated"])(
    "ignores clean read error for server-backed sessions after %s without exit",
    (marker) => {
      vi.useFakeTimers();
      try {
        const report = vi.fn();
        const tracker = new AdapterLifecycle(report, { expectExit: false });
        if (marker === "disconnect") {
          tracker.received({ type: "request", command: "disconnect" });
        } else {
          tracker.sent({ type: "event", event: "terminated" });
        }
        tracker.error(new Error("read error"));
        vi.runAllTimers();
        expect(report).not.toHaveBeenCalled();
      } finally {
        vi.useRealTimers();
      }
    }
  );

  it("reports an unexpected read error immediately for server-backed sessions", () => {
    const report = vi.fn();
    const tracker = new AdapterLifecycle(report, { expectExit: false });
    tracker.error(new Error("read error"));
    expect(report).toHaveBeenCalledExactlyOnceWith("read error");
  });
});
