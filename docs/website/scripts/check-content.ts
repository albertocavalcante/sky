// Check language labels in Markdown and MDX throughout the repository.
// On website pages, also catch mistakes that the Astro build accepts:
//
// - a top-level heading in the body. Starlight already renders the frontmatter
//   title as the page's H1, so the page would show two titles.
// - emoji and symbol glyphs. A fence that shows the real output of a tool can
//   keep them with the word `verbatim-output` after the language.
// - d2 fences. Nothing renders them; diagrams are Astro components.
//
// Run with `bun run check`.

import { $, Glob } from 'bun';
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

// Shared syntax (even a whole function) is common. In Sky's docs it defaults
// to Starlark. A .py or .pyi title identifies an otherwise ambiguous Python sample.
function languageProblem(info: string, body: string): string | undefined {
	const language = info.split(/\s+/, 1)[0];
	if (!/^(?:py|python3?|starlark|bzl|bazel|build|star)$/i.test(language)) return;
	// Ignore comments and string contents, including multiline docstrings.
	// Calls such as load(...) and type annotations are legal in both languages.
	const code = body.replace(/#[^\n]*|("""|'''|"|')(?:\\[\s\S]|(?!\1)[^\\])*(?:\1|$)/g, '');
	const python =
		/\btitle=["'][^"']+\.pyi?["']/.test(info) ||
		/^\s*#[ \t]*\S+\.pyi?[ \t]*(?:\n|$)/.test(body) ||
		/^[ \t]*(?:import\s+\w|from\s+[.\w]+\s+import\b|class\s+\w|async\s+def\b|try\s*:|raise\s+\w)/m.test(code);
	if (python && language !== 'python') return 'use python for Python code and stubs';
	if (!python && language !== 'starlark') {
		return 'use starlark for Starlark code. For ambiguous Python, use python title="example.py"';
	}
}

type Scope = 'page' | 'repository' | 'example';

export function checkContent(source: string, scope: Scope = 'page'): Problem[] {
	const problems: Problem[] = [];
	const lines = source.split(/\r?\n/);
	let fence: { start: number; info: string; mark: string; quoted: boolean; verbatim: boolean } | undefined;
	let comment: string | undefined;
	let inFrontmatter = lines[0] === '---';

	function checkFence(end: number) {
		if (!fence) return;
		const { start, info, quoted } = fence;
		const body = lines.slice(start + 1, end)
			.map((line) => quoted ? line.replace(/^[\s>]+/, '') : line)
			.join('\n');
		const message = languageProblem(info, body);
		if (message) problems.push({ line: start + 1, message });
		// skydoc shows generated Markdown inside a longer fence. Inspect one
		// level, without applying page heading or glyph rules to example output.
		if (scope !== 'example' && /^(?:md|markdown|mdx)(?:\s|$)/i.test(info)) {
			for (const problem of checkContent(body, 'example')) {
				problems.push({ line: start + 1 + problem.line, message: problem.message });
			}
		}
	}

	lines.forEach((text, index) => {
		const report = (message: string) => problems.push({ line: index + 1, message });

		let visible = text;

		if (inFrontmatter) {
			if (index > 0 && text === '---') inFrontmatter = false;
		} else if (fence) {
			// A closing fence has the same character, is at least as long, and has no info.
			const closer = (fence.quoted ? /^[\s>]*(`{3,}|~{3,})\s*$/ : /^\s*(`{3,}|~{3,})\s*$/).exec(text);
			if (closer?.[1].startsWith(fence.mark)) {
				checkFence(index);
				fence = undefined;
				return;
			}
		} else {
			const opener = comment ? null : FENCE.exec(text);
			if (opener) {
				const info = opener[3].split(/\s+/);
				fence = {
					start: index,
					info: opener[3],
					mark: opener[2],
					quoted: opener[1].includes('>'),
					verbatim: info.includes(VERBATIM),
				};
				if (scope === 'page' && info[0].toLowerCase() === 'd2') {
					report('d2 fence: draw the diagram as a component in src/components/diagrams/');
				}
			} else {
				const outside = prose(text, comment);
				comment = outside.end;
				if (scope !== 'page') return;
				// Comments and inline code can hold a glyph too, but there an entity is only text.
				visible = text + decodeEntities(outside.text);
				if (HASH_H1.test(outside.text) || /<h1(?=[\s>/]|$)/i.test(outside.text)) {
					report('second H1: the frontmatter title is already the page heading, so start at ##');
				} else if (/^[\s>]*=+\s*$/.test(outside.text) && /[^\s>]/.test(lines[index - 1])) {
					report('second H1 (underlined with =): start at ##');
				}
			}
		}

		if (scope !== 'page' || fence?.verbatim) return;
		const glyphs = new Set((visible.match(GLYPH) ?? []).filter((glyph) => !TEXT_SIGNS.has(glyph)));
		if (glyphs.size > 0) {
			report(
				`emoji or symbol glyph ${[...glyphs].join(' ')}: use words. ` +
					`For real tool output, add ${VERBATIM} after the fence language`
			);
		}
	});

	checkFence(lines.length);
	return problems;
}

if (import.meta.main) {
	const root = fileURLToPath(new URL('../../../', import.meta.url));
	const pages = 'docs/website/src/content/docs/';
	const files = new Set([...new Glob('**/*.{md,mdx}').scanSync(root + pages)].map((file) => pages + file));
	if (files.size === 0) {
		console.error(`check-content: no pages in ${root}${pages}`);
		process.exit(1);
	}

	const listed = await $`git ls-files -z -- '*.md' '*.mdx'`.cwd(root).text();
	for (const file of listed.split('\0')) {
		if (file && !file.startsWith(pages)) files.add(file);
	}

	let count = 0;
	for (const file of [...files].sort()) {
		const scope = file.startsWith(pages) ? 'page' : 'repository';
		for (const { line, message } of checkContent(await Bun.file(root + file).text(), scope)) {
			console.error(`${file}:${line}: ${message}`);
			count++;
		}
	}
	if (count > 0) {
		console.error(`\ncheck-content: ${count} problem(s) in ${files.size} files`);
		process.exit(1);
	}
	console.log(`check-content: ${files.size} files are fine`);
}
