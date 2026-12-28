import { describe, expect, test } from 'bun:test';
import { checkContent } from './check-content';

const page = (body: string) => `---\ntitle: Page\n---\n\n${body}\n`;
const lines = (body: string) => checkContent(page(body)).map((problem) => problem.line);

describe('second H1', () => {
	test.each([
		['a hash heading', '# Page'],
		['an indented hash heading', '   # Page'],
		['a hash heading at any indent, as MDX has no indented code', '    # Page'],
		['a hash heading indented with a tab', '\t# Page'],
		['a hash heading in a quote', '> # Page'],
		['a hash heading in a list', '- # Page'],
		['a hash heading in a numbered quote', '1. > # Page'],
		['a hash heading before a comment', '# Page {/* note'],
		['an HTML heading', '<h1 class="x">Page</h1>'],
		['an HTML heading with its attributes on the next line', '<h1\n  class="x">Page</h1>'],
	])('reports %s', (_, body) => expect(lines(body)).toEqual([5]));

	test.each(['Page\n====', '    Page\n    ====', '> Page\n> ===='])(
		'reports an underlined heading: %j',
		(body) => expect(lines(body)).toEqual([6])
	);

	test('reports a heading in a component and in a list step', () =>
		expect(lines('<TabItem>\n    # Page\n</TabItem>\n1. step\n\n    # Page')).toEqual([6, 10]));

	test.each([
		['lower headings', '## Section\n\n### Part'],
		['a comment in a fence', '```bash\n# install\n```'],
		['a comment in a fence inside a list', '- step\n\n  ```bash\n  # install\n  ```'],
		['a comment in a tilde fence', '~~~starlark\n# note\n~~~'],
		['a comment in a fence inside a quote', '> ```bash\n> # install\n> ```'],
		['a comment in a fence that starts a list item', '- ```bash\n  # install\n  ```'],
		['a quoted fence shown in a fence', '```md\n> ```\n# Page\n```'],
		['a heading tag in inline code', 'Starlight renders the `<h1>` and ``a ` <h1>``.'],
		['a heading tag in an MDX comment', '{/* <h1> */}'],
		['a heading in an MDX comment', '{/*\n# Page\n```\n*/}\ntext'],
		['a heading in an HTML comment', '<!--\n# Page\n<h1>\n-->\ntext'],
		['a comment opener in inline code', 'Write `{/*` or `<!--`.'],
		['a hash without a space', '#535 is merged'],
		['a line of equals signs after an empty line', 'text\n\n===='],
		['a fence that contains a shorter fence', '````md\n```\n# Page\n```\n````'],
	])('allows %s', (_, body) => expect(lines(body)).toEqual([]));

	test('does not take inline code for a fence', () =>
		expect(lines('```code```\n# Page')).toEqual([6]));

	test('allows a comment in the frontmatter', () =>
		expect(checkContent('---\n# note\ntitle: Page\n---\n')).toEqual([]));

	test('sees a heading after a comment has closed', () =>
		expect(lines('{/*\nnote\n*/}\n# Page')).toEqual([8]));

	test('sees a heading after a fence has closed', () =>
		expect(lines('```bash\n# install\n```\n# Page')).toEqual([8]));
});

describe('glyphs', () => {
	test.each(['✅', '⚠️', '⏭️', '🧪', '✓', '✗', '★', '🇧🇷', '1️⃣', '#⃣'])('reports %s', (glyph) =>
		expect(lines(`| Tests | ${glyph} |`)).toEqual([5])
	);

	test.each(['&#x2705;', '&#9989;', '&check;', '&cross;', '&#x1F1E7;'])('reports %s', (entity) =>
		expect(lines(`| Tests | ${entity} |`)).toEqual([5])
	);

	test.each(['&amp; &lt; &#123; &#x2192; &#xFFFFFFFF;', '`&#x2705;`', 'Step 1, item #2, 3*4'])(
		'allows %s',
		(body) => expect(lines(body)).toEqual([])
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

describe('Starlark and Python', () => {
	test.each([
		'```python\nload(":defs.bzl", "build")\n```',
		'   ~~~python title="config.sky"\n   def configure(): ...\n   ~~~',
		'> ```python\n> x = 1\n> ```',
		'```starlark\nfrom typing import Any\n```',
		'```starlark\nclass Env:\n    region: str\n```',
		'```starlark title="script.py"\nprint(1)\n```',
		'```py\nimport sys\n```',
		'```bzl\nrule()\n```',
	])('reports the opening line for %j', (body) => expect(lines(body)).toEqual([5]));

	test.each([
		'```starlark\nmessage = """\nclass Example:\n    pass\n"""\n```',
		'```python title="example.py"\nload("model.pkl", "rb")\n```',
		'```python\n# example.py\nprint(1)\n```',
		'```python\nfrom typing import Any\n```',
		'```python\ndialect(name = "ports")\nclass Port:\n    number: int\n```',
		'```python title="example.py"\nprint(1)\n```',
		'```starlark\n# import is unavailable\nload(":defs.bzl", "f")\n```',
		'```starlark\ndef f(x: int) -> int:\n    return x\n```',
		'````text\n```python\nx = 1\n```\n````',
	])('allows %j', (body) => expect(lines(body)).toEqual([]));

	test('checks README fences without imposing website style rules', () => {
		const problems = checkContent('# Title\n\n```python\nfoo()\n```', 'repository');
		expect(problems.map((p) => p.line)).toEqual([3]);
		expect(problems[0].message).toContain('starlark');
	});

	test('checks generated Markdown examples', () =>
		expect(lines('````markdown\n# Output\n```python\ndef f()\n```\n````')).toEqual([7]));
});
