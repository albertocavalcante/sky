/**
 * Collects the licence texts of everything the packaged extension contains from
 * other people. The packages come from esbuild's list of what it bundled, plus
 * their dependencies, because some packages ship files that already contain
 * those. Anything whose origin or licence is unclear stops the packaging.
 */
import { existsSync, readdirSync, readFileSync, realpathSync } from "node:fs";
import { basename, dirname, join } from "node:path";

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
  dependencies?: Record<string, string>;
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

/** Node's lookup: the closest `node_modules` that has the package. */
function findDependency(from: string, name: string): string {
  let directory = from;
  while (dirname(directory) !== directory) {
    const candidate = join(directory, "node_modules", name);
    if (existsSync(join(candidate, "package.json"))) {
      return realpathSync(candidate);
    }
    directory = dirname(directory);
  }
  throw new Error(`${name}, a dependency of ${from}, is not installed`);
}

function addWithDependencies(directory: string, packages: Set<string>): void {
  if (packages.has(directory)) {
    return;
  }
  packages.add(directory);
  for (const name of Object.keys(readManifest(directory).dependencies ?? {})) {
    addWithDependencies(findDependency(directory, name), packages);
  }
}

/** The packages whose code a prebuilt file already contains, by its source map. */
function prebuiltFrom(file: string): string[] {
  if (!existsSync(`${file}.map`)) {
    if (basename(file).includes(".min.")) {
      throw new Error(`${file} is minified and has no source map, so its contents are unknown`);
    }
    return [];
  }
  const { sources } = JSON.parse(readFileSync(`${file}.map`, "utf8")) as { sources: string[] };
  return sources.flatMap((source) => {
    const inside = source.split("node_modules/").at(-1);
    const name = /^(?:@[^/]+\/)?[^/]+/u.exec(inside ?? "")?.[0];
    return source.includes("node_modules/") && name !== undefined ? [name] : [];
  });
}

/** `bundled` are the files esbuild put into the extension. */
export function createNotices(bundled: readonly string[]): string {
  const files = bundled.filter((file) => file.includes("node_modules/"));
  const packages = new Set<string>();
  for (const file of files) {
    addWithDependencies(realpathSync(packageOf(file)), packages);
  }
  const names = new Set([...packages].map((directory) => readManifest(directory).name));
  for (const file of files) {
    for (const name of prebuiltFrom(file)) {
      if (!names.has(name)) {
        throw new Error(`${file} contains ${name}, whose licence is not included`);
      }
    }
  }
  return [
    "Sky - Starlark contains the following third-party software.",
    ...[...packages].map((directory) => packageSection(directory)).sort(),
    ...VENDORED.map(({ title, details, files: texts }) =>
      section(title, details, texts.map(readText))
    ),
    "",
  ].join("\n\n");
}

export interface Metafile {
  outputs: Record<string, { inputs: Record<string, { bytesInOutput: number }> }>;
}

/** The files that really ended up in the bundle. */
export function bundledFiles({ outputs }: Metafile): string[] {
  return Object.values(outputs)
    .flatMap((output) => Object.entries(output.inputs))
    .filter(([, { bytesInOutput }]) => bytesInOutput > 0)
    .map(([file]) => file);
}
