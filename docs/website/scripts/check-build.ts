// Fails if a built page still has LATEST_RELEASE in place of the version.
// `bun run build` runs it.

import { Glob } from 'bun';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../dist/', import.meta.url));
const pages = [...new Glob('**/*.html').scanSync(root)];
if (pages.length === 0) throw new Error(`check-build: no pages in ${root}`);

const left: string[] = [];
for (const page of pages) {
	if ((await Bun.file(root + page).text()).includes('LATEST_RELEASE')) left.push(page);
}
if (left.length > 0) {
	console.error(`check-build: LATEST_RELEASE was not replaced in ${left.join(', ')}`);
	process.exit(1);
}
