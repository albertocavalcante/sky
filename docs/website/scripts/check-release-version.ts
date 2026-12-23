// Finds versions of Sky written into a page, which are outdated after the next
// release. Only latest-release.json has the version: the website's pages write
// LATEST_RELEASE, and other files link to the releases page. CHANGELOG.md and the
// archive are history.
//
// Run with `bun run check`.

import { $ } from 'bun';
import { fileURLToPath } from 'node:url';
import latestRelease from '../latest-release.json';

// Other projects have versions too, so take only pre-releases, which nothing else in
// these files has, and links to a release of Sky.
const VERSION = /\bv?\d+\.\d+\.\d+-rc\.\d+\b|(?<=albertocavalcante\/sky\/releases\/(?:tag|download)\/)v?\d[\w.-]*/g;

export function writtenVersions(source: string): { line: number; version: string }[] {
	return source
		.split('\n')
		.flatMap((text, index) => (text.match(VERSION) ?? []).map((version) => ({ line: index + 1, version })));
}

if (import.meta.main) {
	const root = fileURLToPath(new URL('../../../', import.meta.url));
	const listed = await $`git ls-files -z -- '*.md' '*.mdx' ':!CHANGELOG.md' ':!docs/archive'`.cwd(root).text();
	const files = listed.split('\0').filter(Boolean);
	if (files.length === 0) throw new Error(`check-release-version: no pages in ${root}`);

	let count = 0;
	for (const file of files) {
		for (const { line, version } of writtenVersions(await Bun.file(root + file).text())) {
			const hint = file.startsWith('docs/website/src/')
				? 'write LATEST_RELEASE'
				: 'link to https://github.com/albertocavalcante/sky/releases without a version';
			console.error(`${file}:${line}: ${version} (the latest is ${latestRelease.version}): ${hint}`);
			count++;
		}
	}
	if (count > 0) process.exit(1);
	console.log(`check-release-version: ${files.length} files name no version`);
}
