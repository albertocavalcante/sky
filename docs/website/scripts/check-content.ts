// Checks the page sources for mistakes that the Astro build accepts:
//
// - a top-level heading in the body. Starlight already renders the frontmatter
//   title as the page's H1, so the page would show two titles.
// - emoji and symbol glyphs. A fence that shows the real output of a tool can
//   keep them with the word `verbatim-output` after the language.
// - d2 fences. Nothing renders them; diagrams are Astro components.
//
// Run with `bun run check`.

import { Glob } from 'bun';
import { fileURLToPath } from 'node:url';

export interface Problem {
	line: number;
	message: string;
}

const VERBATIM = 'verbatim-output';

// Pictographs, plus the Miscellaneous Symbols and Dingbats blocks, which hold
// check marks and crosses that are not emoji. Arrows, box drawing and the
// signs below are ordinary text.
const GLYPH = /[\p{Extended_Pictographic}\u2600-\u27BF]/gu;
const TEXT_SIGNS = new Set(['©', '®', '™', '↔', '↕', '↩', '↪']);

export function checkContent(source: string): Problem[] {
	const problems: Problem[] = [];
	const lines = source.split(/\r?\n/);
	let fence: { mark: string; verbatim: boolean } | undefined;
	let inFrontmatter = lines[0] === '---';

	lines.forEach((text, index) => {
		const report = (message: string) => problems.push({ line: index + 1, message });

		// ```code``` on one line is inline code, not a fence.
		const opener = /^\s*(`{3,}(?!.*`)|~{3,})\s*(.*)$/.exec(text);
		if (inFrontmatter) {
			if (index > 0 && text === '---') inFrontmatter = false;
		} else if (fence) {
			// A closing fence has the same character, is at least as long, and has no info.
			if (opener && opener[1].startsWith(fence.mark) && opener[2] === '') {
				fence = undefined;
				return;
			}
		} else if (opener) {
			const info = opener[2].split(/\s+/);
			fence = { mark: opener[1], verbatim: info.includes(VERBATIM) };
			if (info[0].toLowerCase() === 'd2') {
				report('d2 fence: draw the diagram as a component in src/components/diagrams/');
			}
		} else if (/^ {0,3}#(\s|$)/.test(text) || /<h1[\s>]/i.test(text)) {
			report('second H1: the frontmatter title is already the page heading, so start at ##');
		} else if (/^ {0,3}=+\s*$/.test(text) && lines[index - 1]?.trim()) {
			report('second H1 (underlined with =): start at ##');
		}

		if (fence?.verbatim) return;
		const glyphs = new Set((text.match(GLYPH) ?? []).filter((glyph) => !TEXT_SIGNS.has(glyph)));
		if (glyphs.size > 0) {
			report(
				`emoji or symbol glyph ${[...glyphs].join(' ')}: use words. ` +
					`For real tool output, add ${VERBATIM} after the fence language`
			);
		}
	});

	return problems;
}

if (import.meta.main) {
	const root = fileURLToPath(new URL('../src/content/docs/', import.meta.url));
	const files = [...new Glob('**/*.{md,mdx}').scanSync(root)].sort();
	if (files.length === 0) {
		console.error(`check-content: no pages in ${root}`);
		process.exit(1);
	}

	let count = 0;
	for (const file of files) {
		for (const { line, message } of checkContent(await Bun.file(root + file).text())) {
			console.error(`src/content/docs/${file}:${line}: ${message}`);
			count++;
		}
	}
	if (count > 0) {
		console.error(`\ncheck-content: ${count} problem(s) in ${files.length} pages`);
		process.exit(1);
	}
	console.log(`check-content: ${files.length} pages are fine`);
}
