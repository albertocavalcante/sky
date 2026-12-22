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
// Flags are pairs of regional indicators, and keycaps end in U+20E3.
const GLYPH =
	/[0-9#*]\uFE0F?\u20E3|[\u{1F1E6}-\u{1F1FF}]{1,2}|[\p{Extended_Pictographic}\u2600-\u27BF]/gu;
const TEXT_SIGNS = new Set(['©', '®', '™', '↔', '↕', '↩', '↪']);

// What can stand before a block: any indent, because MDX has no indented code,
// and the markers of quotes and list items.
const PREFIX = String.raw`(?:[\s>]|(?:[-*+]|\d+[.)])\s)*`;
const HASH_H1 = new RegExp(String.raw`^${PREFIX}#(\s|$)`);
// ```code``` on one line is inline code, not a fence.
const FENCE = new RegExp('^(' + PREFIX + ')(`{3,}(?!.*`)|~{3,})\\s*(.*)$');

// Entities by name that stand for a glyph.
const NAMED: Record<string, string> = { check: '✓', checkmark: '✓', cross: '✗', star: '☆', starf: '★' };

function decodeEntities(text: string): string {
	return text.replace(/&(?:#x([0-9a-f]+)|#(\d+)|(\w+));/gi, (entity, hex, decimal, name) => {
		if (name) return NAMED[name] ?? entity;
		const code = hex ? parseInt(hex, 16) : parseInt(decimal, 10);
		return code <= 0x10ffff ? String.fromCodePoint(code) : entity;
	});
}

/** Removes inline code and comments. `end` is what closes a comment that is still open. */
function prose(text: string, end: string | undefined): { text: string; end?: string } {
	let kept = '';
	for (;;) {
		if (end) {
			const at = text.indexOf(end);
			if (at < 0) return { text: kept, end };
			text = text.slice(at + end.length);
			end = undefined;
			// Text after a comment is not at the start of the line.
			kept += '`';
		}
		const start = /`+|\{\/\*|<!--/.exec(text);
		if (!start) return { text: kept + text };
		const [mark] = start;
		kept += text.slice(0, start.index) + '`';
		text = text.slice(start.index + mark.length);
		if (mark[0] === '`') {
			const close = new RegExp(`(?<!\`)${mark}(?!\`)`).exec(text);
			if (close) text = text.slice(close.index + mark.length);
		} else {
			end = mark === '<!--' ? '-->' : '*/';
		}
	}
}

export function checkContent(source: string): Problem[] {
	const problems: Problem[] = [];
	const lines = source.split(/\r?\n/);
	let fence: { mark: string; quoted: boolean; verbatim: boolean } | undefined;
	let comment: string | undefined;
	let inFrontmatter = lines[0] === '---';

	lines.forEach((text, index) => {
		const report = (message: string) => problems.push({ line: index + 1, message });

		let visible = text;

		if (inFrontmatter) {
			if (index > 0 && text === '---') inFrontmatter = false;
		} else if (fence) {
			// A closing fence has the same character, is at least as long, and has no info.
			const closer = (fence.quoted ? /^[\s>]*(`{3,}|~{3,})\s*$/ : /^\s*(`{3,}|~{3,})\s*$/).exec(text);
			if (closer?.[1].startsWith(fence.mark)) {
				fence = undefined;
				return;
			}
		} else {
			const opener = comment ? null : FENCE.exec(text);
			if (opener) {
				const info = opener[3].split(/\s+/);
				fence = {
					mark: opener[2],
					quoted: opener[1].includes('>'),
					verbatim: info.includes(VERBATIM),
				};
				if (info[0].toLowerCase() === 'd2') {
					report('d2 fence: draw the diagram as a component in src/components/diagrams/');
				}
			} else {
				const outside = prose(text, comment);
				comment = outside.end;
				// Comments and inline code can hold a glyph too, but there an entity is only text.
				visible = text + decodeEntities(outside.text);
				if (HASH_H1.test(outside.text) || /<h1(?=[\s>/]|$)/i.test(outside.text)) {
					report('second H1: the frontmatter title is already the page heading, so start at ##');
				} else if (/^[\s>]*=+\s*$/.test(outside.text) && /[^\s>]/.test(lines[index - 1])) {
					report('second H1 (underlined with =): start at ##');
				}
			}
		}

		if (fence?.verbatim) return;
		const glyphs = new Set((visible.match(GLYPH) ?? []).filter((glyph) => !TEXT_SIGNS.has(glyph)));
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
