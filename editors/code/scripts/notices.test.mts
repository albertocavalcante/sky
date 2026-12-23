import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { build } from "esbuild";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { bundledFiles, createNotices } from "./notices.mts";

let root = "";

/** Creates a package and returns a file in it, as esbuild lists it. */
function install(
  name: string,
  license: string | undefined,
  ...files: [name: string, text: string][]
): string {
  const directory = join(root, "node_modules", name);
  mkdirSync(join(directory, "lib"), { recursive: true });
  writeFileSync(
    join(directory, "package.json"),
    JSON.stringify({ name, version: "1.0.0", license })
  );
  writeFileSync(join(directory, "lib/package.json"), '{ "type": "module" }');
  for (const [file, text] of files) {
    writeFileSync(join(directory, file), text);
  }
  return join(directory, "lib/index.js");
}

describe("createNotices", () => {
  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), "sky-notices-"));
  });
  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  it("includes each bundled package once, with all its legal texts", () => {
    const file = install(
      "one",
      "MIT",
      ["License.txt", "Copyright One"],
      ["thirdpartynotices.txt", "Copyright Two"],
      ["README.md", "not a licence"]
    );
    const notices = createNotices([file, file, "src/extension.ts"]);
    expect(notices.match(/^one 1\.0\.0$/gmu)).toHaveLength(1);
    expect(notices).toContain("Copyright One");
    expect(notices).toContain("Copyright Two");
    expect(notices).not.toContain("not a licence");
  });

  it("includes what a prebuilt file already contains", () => {
    const file = install("outer", "MIT", ["LICENSE", "Copyright Outer"]);
    install("@scope/inner", "MIT", ["LICENSE", "Copyright Inner"]);
    const manifest = { name: "outer", version: "1.0.0", license: "MIT" };
    const outer = join(root, "node_modules/outer/package.json");
    const sources = ["../src/index.ts", "../../node_modules/@scope/inner/src/index.ts"];
    writeFileSync(`${file}.map`, JSON.stringify({ sources }));

    expect(() => createNotices([file])).toThrow("contains @scope/inner, whose licence is not");

    const dependencies = { ["@scope/inner"]: "^1.0.0" };
    writeFileSync(outer, JSON.stringify({ ...manifest, dependencies }));
    expect(createNotices([file])).toContain("Copyright Inner");
  });

  it("refuses a minified file without a source map", () => {
    const file = install("one", "MIT", ["LICENSE", "text"]).replace("index.js", "index.min.js");
    expect(() => createNotices([file])).toThrow("its contents are unknown");
  });

  it("covers what the real bundle contains", async () => {
    const { metafile } = await build({
      entryPoints: ["src/extension.ts"],
      bundle: true,
      external: ["vscode"],
      metafile: true,
      platform: "node",
      write: false,
    });
    const notices = createNotices(bundledFiles(metafile));
    for (const name of ["basevsc", "vscode-languageclient", "minimatch", "balanced-match"]) {
      expect(notices).toMatch(new RegExp(`^${name} \\d`, "mu"));
    }
  });

  it("leaves out files that esbuild dropped", () => {
    const inputs = { used: { bytesInOutput: 1 }, dropped: { bytesInOutput: 0 } };
    expect(bundledFiles({ outputs: { out: { inputs } } })).toEqual(["used"]);
  });

  it("includes the files copied from other projects", () => {
    const notices = createNotices([]);
    expect(notices).toContain("Copyright (c) 2015 MagicStack Inc.");
    expect(notices).toContain("Apache License");
  });

  it("refuses a package without a licence text", () => {
    const file = install("one", "MIT", ["NOTICE.txt", "a notice alone is not enough"]);
    expect(() => createNotices([file])).toThrow("one 1.0.0 has no licence text");
  });

  it.each([undefined, "GPL-3.0-only", "(MIT OR GPL-3.0-only)"])(
    "refuses a licence nobody has checked: %s",
    (license) => {
      const file = install("one", license, ["LICENSE", "text"]);
      expect(() => createNotices([file])).toThrow("one 1.0.0: check whether its licence allows");
    }
  );

  it("is part of the packaged extension", () => {
    const included = readFileSync(".vscodeignore", "utf8").split("\n");
    expect(included).toContain("!ThirdPartyNotices.txt");
  });
});
