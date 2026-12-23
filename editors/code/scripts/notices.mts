/**
 * Writes the licence texts of everything the packaged extension contains from
 * other people. The packages come from esbuild's list of what it bundled, so a
 * new dependency cannot be forgotten: without a licence text, packaging fails.
 */
import { existsSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

/** Licences that only ask for their text to be included. Think before adding one. */
const ACCEPTED = new Set([
  "Apache-2.0",
  "BlueOak-1.0.0",
  "BSD-2-Clause",
  "BSD-3-Clause",
  "ISC",
  "MIT",
]);

const LICENCE_FILE = /^(?:licen[cs]e|copying|notice|third-?party-?notices)/iu;

const VENDORED = [
  {
    title: "Starlark grammar (syntaxes/starlark.tmLanguage.json)",
    details:
      "From https://github.com/bazelbuild/vscode-bazel, derived from MagicPython. Not changed.",
    files: ["syntaxes/starlark.tmLanguage.license"],
  },
  {
    title: "vscode-bazel (syntaxes/starlark.tmLanguage.json, language-configuration.json)",
    details:
      "From https://github.com/bazelbuild/vscode-bazel. Licence: Apache-2.0. " +
      "language-configuration.json was changed for Sky.",
    files: ["syntaxes/vscode-bazel.LICENSE"],
  },
];

interface Manifest {
  name?: string;
  version?: string;
  license?: string;
}

const readManifest = (directory: string): Manifest =>
  JSON.parse(readFileSync(join(directory, "package.json"), "utf8")) as Manifest;

/** Some packages have further package.json files inside, without a name or version. */
function packageOf(file: string): string {
  let directory = dirname(file);
  while (dirname(directory) !== directory) {
    if (existsSync(join(directory, "package.json"))) {
      const { name, version } = readManifest(directory);
      if (name !== undefined && version !== undefined) {
        return directory;
      }
    }
    directory = dirname(directory);
  }
  throw new Error(`${file} does not belong to a package`);
}

const section = (title: string, details: string, texts: readonly string[]): string =>
  [`${"=".repeat(80)}\n${title}\n${details}\n${"=".repeat(80)}`, ...texts].join("\n\n");

const readText = (file: string): string =>
  readFileSync(file, "utf8").replaceAll("\r\n", "\n").trim();

function packageSection(directory: string): string {
  const { name, version, license } = readManifest(directory);
  const title = `${String(name)} ${String(version)}`;
  if (license === undefined || !ACCEPTED.has(license)) {
    throw new Error(`${title}: check whether its licence allows bundling: ${String(license)}`);
  }
  const files = readdirSync(directory).filter((file) => LICENCE_FILE.test(file));
  if (!files.some((file) => /^(?:licen[cs]e|copying)/iu.test(file))) {
    throw new Error(`${title} has no licence text`);
  }
  const texts = files.sort().map((file) => readText(join(directory, file)));
  return section(title, `Licence: ${license}`, texts);
}

/** `bundled` are the files esbuild put into the extension. */
export function createNotices(bundled: readonly string[]): string {
  const packages = new Set(
    bundled.filter((file) => file.includes("node_modules/")).map((file) => packageOf(file))
  );
  return [
    "Sky - Starlark contains the following third-party software.",
    ...[...packages].map((directory) => packageSection(directory)).sort(),
    ...VENDORED.map(({ title, details, files }) => section(title, details, files.map(readText))),
    "",
  ].join("\n\n");
}

interface Metafile {
  outputs: Record<string, { inputs: Record<string, { bytesInOutput: number }> }>;
}

if (process.argv[1] === import.meta.filename) {
  const metafile = "out/meta.json";
  const { outputs } = JSON.parse(readFileSync(metafile, "utf8")) as Metafile;
  const inputs = Object.values(outputs).flatMap((output) => Object.entries(output.inputs));
  const bundled = inputs.filter(([, { bytesInOutput }]) => bytesInOutput > 0).map(([file]) => file);
  writeFileSync("ThirdPartyNotices.txt", createNotices(bundled));
  rmSync(metafile);
}
