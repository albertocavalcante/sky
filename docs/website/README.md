# Sky documentation

This Astro/Starlight site contains the Sky tool reference, installation and
getting-started guides, and Starlark language documentation. The published site
is [Sky documentation](https://albertocavalcante.github.io/sky/).

## Requirements

- [Bun](https://bun.sh). CI uses version 1.5.0, set in the
  [documentation workflow](../../.github/workflows/docs.yml).
- [Node.js](https://nodejs.org) 22.23.4 or later, which Astro needs. CI uses the
  version in `.node-version`.

## Develop and validate

From the root of a Sky checkout, install the existing frozen dependency set:

```bash
cd docs/website
bun install --frozen-lockfile
bun run dev
```

Run the install again after a pull that changes `bun.lock`. The pre-push hook
builds with what is in `node_modules`, so an old install can fail there.

The dev server prints its local address. The site is served under the
`/sky/` base path (normally `http://localhost:4321/sky/`).

Run the page checks and the production build before submitting a documentation
change:

```bash
bun run check
bun run build
bun run preview
```

The build writes `dist/` and runs `starlight-links-validator` to check
internal links. Preview the generated site and confirm the changed pages
and their navigation work.

## Where to edit

| Path                                                    | Purpose                                            |
| ------------------------------------------------------- | -------------------------------------------------- |
| `src/content/docs/`                                     | Markdown and MDX pages; filenames determine routes |
| `src/components/diagrams/`                              | Diagrams, drawn as SVG in Astro components         |
| `src/components/ToolIndex.astro`                        | The list of tools on the home page                 |
| `src/styles/global.css`                                 | Theme colours and shared site styles               |
| `astro.config.ts`                                       | Site base path, sidebar and Starlight options      |
| `scripts/check-*.ts`                                    | The checks of `bun run check` and `bun run build`  |
| `latest-release.json`                                   | The version that the pages show                    |
| `public/`                                               | Static assets                                      |
| `src/content.config.ts`                                 | Starlight documentation collection                 |
| `starlark.tmLanguage.json`, `textproto.tmLanguage.json` | Code highlighting grammars                         |
| `package.json`, `bun.lock`                              | Site dependencies and scripts                      |

Write `LATEST_RELEASE` where the body of an `.mdx` page needs the version of the
latest release, also in links and code. The build fills it in from `latest-release.json`, and
`bun run check` fails for a pre-release version, or a link to a release of Sky,
that is written out.

When adding pages, update the sidebar in `astro.config.ts` if users should
reach them through the navigation. Site links must include the `/sky/` base
path. Keep installation instructions in the canonical
[installation page](src/content/docs/getting-started/installation.mdx).

## Authoring

Use `starlark` for Starlark fences, including BUILD files, Tiltfiles and Sky
configuration. Use `python` for Python and its `.pyi` stubs. When a Python
example could be either language, give it a filename, for example
`` ```python title="example.py" ``. The check recognizes common Python syntax
such as imports and classes, and assumes Starlark for shared syntax.

`bun run check` checks these labels across tracked Markdown and MDX files.
It also enforces these rules on website pages.

- **One title.** Starlight renders the frontmatter `title` as the page's H1.
  Start the body at `##`. For a shorter name in the navigation, use the
  sidebar `label`, not a second heading.
- **Words, not emoji.** Write Yes, No, Partial, Planned, or the fact itself
  ("Option, off by default"). A label can use Starlight's `<Badge>`. If a
  sample shows what a tool really prints, keep its glyphs and mark the fence:
  `` ```markdown verbatim-output ``. Check the source of the tool first.
- **No D2.** Draw the diagram as described below.

### Add a diagram

Draw one only when it shows something that the text or a table cannot, such as
a fork, a cycle or work in parallel. Check each box and arrow against a primary
source, and name the source in a comment in the file.

1. Copy the closest file in `src/components/diagrams/`, for example
   `TiltUpdate.astro`, and give `Diagram` an `id` that is unique on the page.
2. Write `title` and `desc` for a reader who cannot see the picture. `desc`
   says what happens, not what the shapes look like.
3. Draw both layouts with `Box` and `Arrow`: `wide` is up to 600 units across,
   `narrow` is 280 for phones. One unit is one pixel at full size. SVG text does
   not wrap, so break the lines by hand and leave about 10 units free.
4. Use the `d-` classes from `Diagram.astro` for other shapes and text, and no
   colour values: the classes follow the light and dark themes. The accent marks
   the one thing to notice, and a word has to say it too.
5. Import it in the page and look at it at 1280 and 375 pixels, in both themes:

   ```mdx
   import TiltUpdate from '../../../components/diagrams/TiltUpdate.astro';

   <TiltUpdate />
   ```

### Pitfalls

- Astro removes the space between two inline elements that are on separate lines
  of a component. Keep them on one line, or write `{' '}` between them.
- Markdown turns straight quotes and `--` into typographic ones outside code. Put
  flags and code in backticks, also in headings.
- Put a `<Badge>` on its own line below a heading. In the heading it adds a
  hyphen to the end of the anchor: `## Rules <Badge … />` is `#rules-`.
- An SVG in an `<img>` cannot see the page's CSS, so it ignores the theme
  switch. That is why the diagrams are inline.
- Starlight's own CSS is in cascade layers. Everything in `global.css` wins over
  it in both themes, so a colour set on `:root` needs a value for
  `:root[data-theme='light']` too.
- Do not import all of Tailwind. Its reset removes the markers from every list
  and the underline from every link.
- "Last updated" comes from git history, so CI needs a full clone.
- The link validator checks internal links in production builds only. It does not
  fetch external links.
- "On this page" lists `##` and `###` only.
- When a coding agent runs `astro preview`, Astro 7 moves the server to the
  background. Stop it with `bun run preview stop`.

## CI and publishing

The documentation workflow builds pull requests that touch the website or
its build configuration, using a frozen Bun install. Successful builds on
`main` deploy to GitHub Pages. Pull requests run the page, build and link checks
without publishing the site.
