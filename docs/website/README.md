# Sky documentation

This Astro/Starlight site contains the Sky tool reference, installation and
getting-started guides, and Starlark language documentation. The published site
is [Sky documentation](https://albertocavalcante.github.io/sky/).

## Requirements

- [Bun](https://bun.sh). CI uses version 1.5.0.
- [D2](https://d2lang.com/tour/install) on your PATH. CI installs version
  0.10.1 through the [checksum-verified D2 action](../../.github/actions/setup-d2-verified/).

Use the versions configured by the [documentation workflow](../../.github/workflows/docs.yml)
and the D2 installer when reproducing CI locally.

## Develop and validate

From the root of a Sky checkout, install the existing frozen dependency set:

```bash
cd docs/website
bun install --frozen-lockfile
bun run dev
```

The dev server prints its local address. The site is served under the
`/sky/` base path (normally `http://localhost:4321/sky/`).

Run the production build before submitting a documentation change:

```bash
bun run build
bun run preview
```

The build writes `dist/` and runs `starlight-links-validator` to check
internal links. Preview the generated site and confirm the changed pages
and their navigation work.

## Where to edit

| Path                                                    | Purpose                                                 |
| ------------------------------------------------------- | ------------------------------------------------------- |
| `src/content/docs/`                                     | Markdown and MDX pages; filenames determine routes      |
| `src/assets/`                                           | Images and diagram icons used by the pages              |
| `public/`                                               | Static assets                                           |
| `astro.config.ts`                                       | Site base path, sidebar, Starlight and D2 configuration |
| `src/content.config.ts`                                 | Starlight documentation collection                      |
| `src/styles/global.css`                                 | Shared site styles                                      |
| `starlark.tmLanguage.json`, `textproto.tmLanguage.json` | Code highlighting grammars                              |
| `package.json`, `bun.lock`                              | Site dependencies and scripts                           |

When adding pages, update the sidebar in `astro.config.ts` if users should
reach them through the navigation. Site links must include the `/sky/` base
path. Keep installation instructions in the canonical
[installation page](src/content/docs/getting-started/installation.mdx).

### Diagrams

D2 source lives in fenced blocks in the MDX pages. The `astro-d2` integration
renders diagrams into the git-ignored `public/d2/` directory during development
and production builds. Keep the diagram source with the page.

If you are previewing text changes without D2, use:

```bash
SKIP_D2=true bun run dev
```

Diagrams will be missing when generation is disabled. Run a normal build with
D2 installed before you publish.

## CI and publishing

The documentation workflow builds pull requests that touch the website or
its build configuration, using a frozen Bun install and verified D2 binary.
Successful builds on `main` deploy to GitHub Pages. Pull requests run the
build and link checks without publishing the site.
