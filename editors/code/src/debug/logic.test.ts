import { describe, expect, it } from "vitest";
import { DEBUG_TYPE, extractEvaluatableRange, resolveLaunchConfiguration } from "./logic";

describe("extractEvaluatableRange", () => {
  it("extracts dotted member paths", () => {
    const line = "    deps = ctx.attr.deps";
    const match = extractEvaluatableRange(line, line.indexOf("deps", 15));
    expect(match?.expression).toBe("ctx.attr.deps");
  });

  it("extracts subscripted member expressions with safe keys", () => {
    const line = "    first = cfg.items[0].name";
    const match = extractEvaluatableRange(line, line.indexOf("name"));
    expect(match?.expression).toBe("cfg.items[0].name");

    const strKey = '    val = data["a.b"].count';
    expect(extractEvaluatableRange(strKey, strKey.indexOf("count"))?.expression).toBe(
      'data["a.b"].count'
    );

    const closingBracket = "    x = items[0]";
    expect(extractEvaluatableRange(closingBracket, closingBracket.indexOf("]"))?.expression).toBe(
      "items[0]"
    );
  });

  it("rejects calls inside subscripts, bare call subscripts, strings, keywords, and comments", () => {
    const mutating = "    v = items[queue.pop()].name";
    expect(extractEvaluatableRange(mutating, mutating.indexOf("name"))).toBeUndefined();

    const callSubscript = "    v = foo()[0]";
    expect(extractEvaluatableRange(callSubscript, callSubscript.indexOf("]"))).toBeUndefined();

    const insideString = '    s = "items[0]"';
    expect(extractEvaluatableRange(insideString, insideString.indexOf("items"))).toBeUndefined();

    expect(extractEvaluatableRange("return value", 2)).toBeUndefined();
    expect(extractEvaluatableRange("x = 1 # ctx.attr", 10)).toBeUndefined();
  });
});

describe("resolveLaunchConfiguration", () => {
  it("fills defaults from active Starlark file and workspace folder", () => {
    const cfg = resolveLaunchConfiguration(
      { type: "", name: "", request: "" },
      "/repo/main.star",
      "/repo"
    );
    expect(cfg).toEqual({
      type: DEBUG_TYPE,
      name: "Launch Starlark File",
      request: "launch",
      program: "/repo/main.star",
      cwd: "/repo",
    });
  });

  it("returns undefined when no program or active file is available", () => {
    expect(
      resolveLaunchConfiguration({ type: DEBUG_TYPE, name: "", request: "launch" })
    ).toBeUndefined();
  });
});
