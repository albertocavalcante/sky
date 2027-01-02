import { isStarlarkTestFile } from "./debug/logic";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

interface Setting {
  scope?: string;
  description?: string;
}

const manifest = JSON.parse(readFileSync(join(__dirname, "../package.json"), "utf-8")) as {
  publisher: string;
  repository: { type: string; url: string };
  contributes: {
    debuggers: {
      type: string;
      configurationAttributes: { launch: { properties: Record<string, Setting> } };
    }[];
    menus?: { commandPalette: { command: string; when: string }[] };
    configuration: { properties: Record<string, Setting> };
  };
};

/** A setting that names a program, by its key or its description. */
function selectsExecutable([key, setting]: [string, Setting]): boolean {
  return (
    /(path|command|executable|binary|args|env)$/iu.test(key) ||
    /\b(binary|executable|command|program)\b/iu.test(setting.description ?? "")
  );
}

describe("package.json settings", () => {
  it("keeps execution of test fixtures opt-in and explains what runs", () => {
    const adapter = manifest.contributes.debuggers.find((item) => item.type === "sky-starlark");
    const fixtures = adapter?.configurationAttributes.launch.properties["useTestFixtures"];
    expect(fixtures).toMatchObject({ type: "boolean", default: false });
    expect(fixtures?.description).toContain("conftest.star");
    expect(fixtures?.description).toContain("trusted");
  });

  const settings = Object.entries(manifest.contributes.configuration.properties).filter(
    selectsExecutable
  );

  it("keeps inline test actions opt-in and configurable per folder", () => {
    expect(
      manifest.contributes.configuration.properties["sky-starlark.test.codeLens"]
    ).toMatchObject({
      default: false,
      scope: "resource",
    });
  });

  it("finds the server path setting", () => {
    expect(settings.map(([key]) => key)).toContain("sky-starlark.server.path");
  });

  it.each(settings)("does not let a workspace choose what runs: %s", (_key, setting) => {
    expect(setting.scope).toBe("machine");
  });
});

describe("package.json identity", () => {
  it("uses the albertocavalcante publisher and points at the sky repository", () => {
    expect(manifest.publisher).toBe("albertocavalcante");
    expect(manifest.repository.url).toBe("https://github.com/albertocavalcante/sky.git");
  });
});

describe("test command visibility", () => {
  it.each(["sky-starlark.runTest", "sky-starlark.debugTest"])(
    "limits %s to test files",
    (command) => {
      const menu = manifest.contributes.menus?.commandPalette.find(
        (item) => item.command === command
      );
      expect(menu?.when).toContain("resourceScheme == file");
      const pattern = menu?.when.match(/resourceFilename =~ \/(.+)\//u)?.[1];
      expect(pattern).toBeDefined();
      const matches = new RegExp(pattern ?? "", "u");
      for (const file of [
        "test_me.star",
        "me_test.star",
        "note.txt",
        "test_a.bzl",
        "lib.star",
        "a_testXstar",
      ]) {
        expect(matches.test(file)).toBe(isStarlarkTestFile(file));
      }
    }
  );
});
