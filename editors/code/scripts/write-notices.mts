/** Run after the production build, from the directory of the extension. */
import { readFileSync, rmSync, writeFileSync } from "node:fs";
import { bundledFiles, createNotices, type Metafile } from "./notices.mts";

const metafile = "out/meta.json";
const { outputs } = JSON.parse(readFileSync(metafile, "utf8")) as Metafile;
writeFileSync("ThirdPartyNotices.txt", createNotices(bundledFiles({ outputs })));
rmSync(metafile);
