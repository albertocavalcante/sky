import { describe, expect, test } from 'bun:test';
import { checkContent } from './check-content';

const page = (body: string) => `---\ntitle: Page\n---\n\n${body}\n`;
const lines = (body: string) => checkContent(page(body)).map((problem) => problem.line);

describe('second H1', () => {
	test.each([
		['a hash heading', '# Page'],
		['an indented hash heading', '   # Page'],
		['an HTML heading', '<h1 class="x">Page</h1>'],
	])('reports %s', (_, body) => expect(lines(body)).toEqual([5]));

	test('reports an underlined heading', () => expect(lines('Page\n====')).toEqual([6]));

	test.each([
		['lower headings', '## Section\n\n### Part'],
		['a comment in a fence', '```bash\n# install\n```'],
		['a comment in a fence inside a list', '- step\n\n  ```bash\n  # install\n  ```'],
		['a comment in a tilde fence', '~~~python\n# note\n~~~'],
		['a fence that contains a shorter fence', '````md\n```\n# Page\n```\n````'],
	])('allows %s', (_, body) => expect(lines(body)).toEqual([]));

	test('does not take inline code for a fence', () =>
		expect(lines('```code```\n# Page')).toEqual([6]));

	test('allows a comment in the frontmatter', () =>
		expect(checkContent('---\n# note\ntitle: Page\n---\n')).toEqual([]));

	test('sees a heading after a fence has closed', () =>
		expect(lines('```bash\n# install\n```\n# Page')).toEqual([8]));
});

describe('glyphs', () => {
	test.each(['✅', '⚠️', '⏭️', '🧪', '✓', '✗', '★'])('reports %s', (glyph) =>
		expect(lines(`| Tests | ${glyph} |`)).toEqual([5])
	);

	test('reports a glyph in the title', () =>
		expect(checkContent('---\ntitle: 🚀 Page\n---\n')).toHaveLength(1));

	test('reports a glyph in an ordinary fence', () =>
		expect(lines('```text\n✅ done\n```')).toEqual([6]));

	test('allows a glyph in a verbatim fence, and only there', () =>
		expect(lines('```text verbatim-output\n✅ done\n```\n✅ done')).toEqual([8]));

	test('allows arrows, box drawing and signs', () =>
		expect(lines('a → b ← c ↔ d ▼ ├── │ ≥ 80% © ®')).toEqual([]));
});

describe('d2', () => {
	test('reports a d2 fence', () => expect(lines('```d2\na -> b\n```')).toEqual([5]));
	test('allows other fences', () => expect(lines('```d\nvoid main() {}\n```')).toEqual([]));
});
