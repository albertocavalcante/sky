import { describe, expect, it } from "vitest";
import {
  buildAdapterArgs,
  DEBUG_TYPE,
  extractEvaluatableRange,
  findTestFunctions,
  isStarlarkTestFile,
  resolveLaunchConfiguration,
} from "./logic";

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
  it("forwards explicit test launch fields without changing their order", () => {
    const config = {
      type: DEBUG_TYPE,
      name: "Test",
      request: "launch",
      mode: "test" as const,
      program: "/repo/a_test.star",
      stubs: ["a.star", "b.star"],
      preludes: ["one.star", "two.star"],
      useTestConfig: true,
      useTestFixtures: true,
    };
    expect(resolveLaunchConfiguration(config, undefined, "/repo")).toEqual({
      ...config,
      cwd: "/repo",
    });
  });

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

  it("resolves Buck2 attach configurations without requiring a program path", () => {
    const cfg = resolveLaunchConfiguration(
      { type: DEBUG_TYPE, name: "", request: "attach" },
      undefined,
      "/repo"
    );
    expect(cfg).toEqual({
      type: DEBUG_TYPE,
      name: "Attach to Starlark",
      request: "attach",
      backend: "buck2",
      cwd: "/repo",
    });
  });
});

describe("isStarlarkTestFile and findTestFunctions", () => {
  it("recognizes skytest file naming conventions", () => {
    expect(isStarlarkTestFile("/repo/math_test.star")).toBe(true);
    expect(isStarlarkTestFile("/repo/test_math.star")).toBe(true);
    expect(isStarlarkTestFile("C:\\repo\\sub\\rules_test.star")).toBe(true);
    expect(isStarlarkTestFile("/repo/math.star")).toBe(false);
    expect(isStarlarkTestFile("/repo/BUILD.bazel")).toBe(false);
  });

  it("finds top-level def test_* functions while skipping comments, nested defs, and docstrings", () => {
    const src = [
      '"""',
      "def test_inside_docstring():",
      '"""',
      "# def test_commented():",
      "def helper():",
      "    def test_nested():",
      "        pass",
      "def test_alpha():",
      "    assert.eq(1, 1)",
      "def test_beta(ctx):",
      "    pass",
      "def test_multiline_param(",
      "    # comment before param",
      "    ctx,",
      "):",
      "    pass",
      "def test_multiline_empty(",
      "    # comment only",
      "):",
      "    pass",
    ].join("\n");
    expect(findTestFunctions(src)).toEqual([
      { name: "test_alpha", line: 7, hasParams: false },
      { name: "test_beta", line: 9, hasParams: true },
      { name: "test_multiline_param", line: 11, hasParams: true },
      { name: "test_multiline_empty", line: 16, hasParams: false },
    ]);
  });

  it.each([
    ["a string that a backslash continues", ['S = "abc\\', 'def test_fake():"'], []],
    ["a raw string that a backslash continues", ["S = r'abc\\", "def test_fake():'"], []],
    ["several continued lines", ['S = "a\\', "b\\", 'def test_fake():"'], []],
    [
      "a string that ends in an escaped backslash",
      ['S = "abc\\\\"', "def test_real():"],
      ["test_real"],
    ],
    ["a backslash outside a string", ["S = 1 + \\", "  2", "def test_real():"], ["test_real"]],
    ["a comment that ends in a backslash", ["# it's \\", "def test_real():"], ["test_real"]],
    ["a string without an end", ['S = "abc', "def test_real():"], ["test_real"]],
    ["quotes of another kind", [`S = "'''"`, "def test_real():"], ["test_real"]],
    ["an empty string", ['S = ""', "def test_real():"], ["test_real"]],
    ["a triple-quoted string after an escape", ['"""\\"""', "def test_fake():", '"""'], []],
  ])("handles %s", (_, lines, want) => {
    for (const end of ["\n", "\r\n"]) {
      expect(findTestFunctions(lines.join(end)).map((test) => test.name)).toEqual(want);
    }
  });
});

describe("buildAdapterArgs", () => {
  it("builds --attach-buck2 args with machine buck2 path, cwd, and preserved empty string flags", () => {
    expect(
      buildAdapterArgs(
        {
          type: DEBUG_TYPE,
          name: "Attach",
          request: "attach",
          backend: "buck2",
          cwd: "/repo",
          buck2Args: ["--isolation-dir=dev", "-c", "foo.bar=", "", "--"],
        },
        "/opt/bin/buck2"
      )
    ).toEqual([
      "--attach-buck2",
      "--buck2=/opt/bin/buck2",
      "--buck2-cwd=/repo",
      "--",
      "--isolation-dir=dev",
      "-c",
      "foo.bar=",
      "",
      "--",
    ]);
  });

  it("returns empty args for normal launch configurations", () => {
    expect(
      buildAdapterArgs(
        { type: DEBUG_TYPE, name: "Launch", request: "launch", program: "/repo/a.star" },
        "/opt/bin/buck2"
      )
    ).toEqual([]);
  });
});
