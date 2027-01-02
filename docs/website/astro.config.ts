import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import starlightLinksValidator from 'starlight-links-validator';
// TODO: Re-enable once published to npm or GitHub Packages
// Currently disabled due to gitpkg.vercel.app rate limits (402 error)
// import starlightSidebarOrphanPages from '@albertocavalcante/starlight-sidebar-orphan-pages';
import sitemap from '@astrojs/sitemap';
import fs from 'node:fs';
import latestRelease from './latest-release.json';

// Load TextMate grammars for syntax highlighting
const starlarkGrammar = JSON.parse(
	fs.readFileSync(new URL('./starlark.tmLanguage.json', import.meta.url), 'utf-8')
);
const textprotoGrammar = JSON.parse(
	fs.readFileSync(new URL('./textproto.tmLanguage.json', import.meta.url), 'utf-8')
);

// A table wider than the page scrolls inside its own box. Browsers do not all
// let the keyboard reach such a box, so give it a tab stop, but only while it
// is too wide, and name it after the heading above it.
const focusableWideTables = `
const headings = [...document.querySelectorAll('main :is(h1, h2, h3, h4, h5, h6)[id]')];
const headingAbove = (table) =>
	headings.findLast((h) => h.compareDocumentPosition(table) & Node.DOCUMENT_POSITION_FOLLOWING);
const update = (table) => {
	if (table.scrollWidth > table.clientWidth + 1) {
		table.tabIndex = 0;
		const heading = headingAbove(table);
		if (heading) table.setAttribute('aria-labelledby', heading.id);
	} else {
		table.removeAttribute('tabindex');
		table.removeAttribute('aria-labelledby');
	}
};
const observer = new ResizeObserver((entries) => entries.forEach(({ target }) => update(target)));
document.querySelectorAll('.sl-markdown-content table').forEach((table) => observer.observe(table));
`;

// The body of an .mdx page writes LATEST_RELEASE, in text, links and code. The version is only in
// latest-release.json.
const fillInLatestRelease = {
	name: 'latest-release',
	enforce: 'pre' as const,
	transform(code: string, id: string) {
		if (/\.mdx(\?|$)/.test(id)) return code.replaceAll('LATEST_RELEASE', latestRelease.version);
	},
};

export default defineConfig({
	site: 'https://albertocavalcante.github.io',
	base: '/sky',
	vite: { plugins: [fillInLatestRelease] },

	// Pages that were merged into others. Astro does not add `base` to a destination.
	redirects: {
		'/starlark/types-roadmap': '/sky/starlark/types/',
		'/starlark-go-x/roadmap': '/sky/starlark-go-x/overview/',
		'/starlark-go-x/technical': '/sky/starlark-go-x/hooks/',
	},

	integrations: [
		sitemap(),
		starlight({
			plugins: [
				starlightLinksValidator(),
				// TODO: Re-enable once published to npm or GitHub Packages
				// starlightSidebarOrphanPages({ failOnOrphans: true }),
			],
			title: 'Sky',
			description: 'A comprehensive toolkit for Starlark development',
			favicon: '/favicon.svg',
			lastUpdated: true,
			defaultLocale: 'root',
			locales: {
				root: {
					label: 'English',
					lang: 'en',
				},
				// Future locales:
				// pt: { label: 'Português', lang: 'pt' },
				// es: { label: 'Español', lang: 'es' },
			},
			tableOfContents: { minHeadingLevel: 2, maxHeadingLevel: 3 },
			expressiveCode: {
				themes: ['github-dark', 'github-light'],
				shiki: {
					langs: [starlarkGrammar, textprotoGrammar],
					langAlias: {
						bzl: 'starlark',
						bazel: 'starlark',
						build: 'starlark',
						star: 'starlark',
						pbtxt: 'textproto',
						prototext: 'textproto',
						txtpb: 'textproto',
					},
				},
				styleOverrides: {
					codeLineHeight: '1.65',
				},
			},
			social: [
				{ icon: 'github', label: 'GitHub', href: 'https://github.com/albertocavalcante/sky' },
			],
			editLink: {
				baseUrl: 'https://github.com/albertocavalcante/sky/edit/main/docs/website/',
			},
			customCss: ['./src/styles/global.css'],
			head: [{ tag: 'script', attrs: { type: 'module' }, content: focusableWideTables }],
			sidebar: [
				{
					label: 'Getting Started',
					items: [
						{ label: 'Introduction', slug: 'getting-started/introduction' },
						{ label: 'Installation', slug: 'getting-started/installation' },
						{ label: 'Quick Start', slug: 'getting-started/quick-start' },
						{ label: 'Troubleshooting', slug: 'getting-started/troubleshooting' },
					],
				},
				{
					label: 'Starlark Language',
					items: [
						{ label: 'What is Starlark?', slug: 'starlark/overview' },
						{ label: 'Language Basics', slug: 'starlark/basics' },
						{ label: 'Type System', slug: 'starlark/types' },
						{ label: 'Implementations', slug: 'starlark/implementations' },
						{ label: 'Best Practices', slug: 'starlark/best-practices' },
						{ label: 'Tooling & IDE Support', slug: 'starlark/tooling' },
						{ label: 'Resources', slug: 'starlark/resources' },
					],
				},
				{
					label: 'Starlark in Practice',
					items: [
						{ label: 'Use Cases Overview', slug: 'starlark/use-cases' },
					{ label: 'Bazel', slug: 'starlark/bazel' },
					{ label: 'Buck2', slug: 'starlark/buck2' },
						{ label: 'Bazel vs Buck2', slug: 'starlark/build-systems-comparison' },
						{ label: 'Skycfg', slug: 'starlark/skycfg-deep-dive' },
						{ label: 'ytt', slug: 'starlark/ytt-deep-dive' },
						{ label: 'Tilt', slug: 'starlark/tilt' },
						{ label: 'Copybara', slug: 'starlark/copybara' },
						{ label: 'Aspect CLI & AXL', slug: 'starlark/aspect-cli-axl' },
					],
				},
				{
					label: 'Tools',
					items: [
						{ label: 'Overview', slug: 'tools/overview' },
						{ label: 'sky', slug: 'tools/sky' },
						{ label: 'sky-ci', slug: 'tools/sky-ci' },
						{ label: 'Sky Test Action', slug: 'tools/action' },
						{ label: 'skyls', slug: 'tools/skyls' },
						{ label: 'skydap', slug: 'tools/skydap' },
						{ label: 'skylint', slug: 'tools/skylint' },
						{ label: 'skyfmt', slug: 'tools/skyfmt' },
						{ label: 'skytest', slug: 'tools/skytest' },
						{ label: 'skycov', slug: 'tools/skycov' },
						{ label: 'skydoc', slug: 'tools/skydoc' },
						{ label: 'skycheck', slug: 'tools/skycheck' },
						{ label: 'skyquery', slug: 'tools/skyquery' },
						{ label: 'skyrepl', slug: 'tools/skyrepl' },
					],
				},
				{
					label: 'Debugging',
					items: [
						{ label: 'Choose a Debugger', slug: 'debugging' },
						{ label: 'Bazel', slug: 'debugging/bazel' },
						{ label: 'Buck2', slug: 'debugging/buck2' },
						{ label: 'How It Works', slug: 'debugging/protocol' },
					],
				},
				{
					label: 'Plugins',
					items: [
						{ label: 'Overview', slug: 'plugins' },
						{ label: 'Quick Start', slug: 'plugins/quick-start' },
						{ label: 'Protocol', slug: 'plugins/protocol' },
						{ label: 'Native Plugins', slug: 'plugins/native' },
						{ label: 'WASM Plugins', slug: 'plugins/wasm' },
						{ label: 'SDK Reference', slug: 'plugins/sdk' },
						{ label: 'Testing', slug: 'plugins/testing' },
						{ label: 'Publishing', slug: 'plugins/publishing' },
					],
				},
				{
					label: 'Coverage',
					items: [
						{ label: 'Getting Started', slug: 'coverage/getting-started' },
						{ label: 'Output Formats', slug: 'coverage/output-formats' },
						{ label: 'CI Integration', slug: 'coverage/ci-integration' },
						{ label: 'IDE Integration', slug: 'coverage/ide-integration' },
					],
				},
				{
					label: 'starlark-go-x',
					items: [
						{ label: 'Overview', slug: 'starlark-go-x/overview' },
						{ label: 'Coverage Hooks API', slug: 'starlark-go-x/hooks' },
						{ label: 'Type Annotations', slug: 'starlark-go-x/type-annotations' },
					],
				},
				{
					label: 'Language Server',
					items: [
						{ label: 'Overview', slug: 'lsp' },
						{ label: 'Custom Dialects', slug: 'lsp/custom-dialects' },
					],
				},
				{
					label: 'Reference',
					items: [{ autogenerate: { directory: 'reference' } }],
				},
			],
		}),
	],
});
