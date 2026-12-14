# Taito CLI documentation site

Documentation for the Go version of Taito CLI, built with [Astro Starlight](https://starlight.astro.build/). Requires Node 22.12 or newer.

## Development

```sh
npm install
npm run dev
```

The site is served at <http://localhost:4321/taito-go/>. Search (Pagefind) works only in a build: run `npm run build && npm run preview`.

| Command                | Description                                                                  |
| ---------------------- | ---------------------------------------------------------------------------- |
| `npm run dev`          | Serve the site with live reload                                              |
| `npm run build`        | Build the site, search index and `llms.txt` files into `dist/`; checks links |
| `npm run preview`      | Serve the built `dist/` locally                                              |
| `npx astro check`      | Type-check the config and content                                            |
| `npm run lint`         | Lint with oxlint                                                             |
| `npm run format`       | Format with oxfmt                                                            |
| `npm run format:check` | Check the formatting without changing files                                  |

The site can be hosted anywhere. `DOCS_SITE` (default `https://taitounited.github.io`) and `DOCS_BASE` (default `/taito-go`) set the origin and base path at build time:

```sh
DOCS_SITE=https://docs.example.com DOCS_BASE=/ npm run build
```

## Content layout

Every page is an `.mdx` file under [`src/content/docs/`](src/content/docs/). The path is the URL: `guides/databases/connect.mdx` is served at `/taito-go/guides/databases/connect/`. The sidebar is defined in [`astro.config.mjs`](astro.config.mjs); add a new page to it explicitly.

| Directory           | Sidebar group                 | Contents                                                      |
| ------------------- | ----------------------------- | ------------------------------------------------------------- |
| `start/`            | Start here                    | What Taito is, installation, quick start, command-line basics |
| `concepts/`         | Concepts                      | One page per concept                                          |
| `guides/`           | Guides                        | Task-oriented guides, one subdirectory per subgroup           |
| `providers/`        | Cloud providers and platforms | One page per provider                                         |
| `extend/`           | Extend Taito                  | Tasks, plugins, remote plugins, SDK, templates                |
| `legacy/`           | Legacy version                | Taito CLI 1.x and the migration guide                         |
| `reference/`        | Reference                     | Plugin catalogue, exit codes, glossary                        |
| `reference/cli/`    | Reference → CLI commands      | **Generated.** Do not edit by hand                            |
| `reference/config/` | Reference → taito.yaml        | **Generated.** Do not edit by hand                            |
| `tutorial/`         | Tutorial                      | The course, `NN-name.mdx`                                     |
| `contributing/`     | Contributing                  | Architecture, development setup, testing, docs, releases      |

`reference/cli/`, `reference/config/` and the JSON Schemas in `public/schema/` are generated from the Go command tree and the `taito.yaml` types by the hidden `taito-go docs reference` and `taito-go docs schema` commands. Run `make docs` in the repository root to regenerate them, and fix wording in the Go code instead of editing them. They appear in the sidebar through `autogenerate`, and oxfmt skips them (see `ignorePatterns` in `.oxfmtrc.json`). A Go test, `TestReferenceIsCurrent`, fails when the committed files are stale.

The full contributor guide, with the style guide, is the [Writing documentation](src/content/docs/contributing/writing-documentation.mdx) page.

## Page conventions

Front matter:

```yaml
---
title: Connect and proxy
description: Open a database shell or a local proxy to a local or remote database with taito-go database connect and proxy.
---
```

- `title` is short and specific; it is the page heading and the search result title.
- `description` is one sentence written for search. It also feeds link previews and `llms.txt`. Quote it if it contains `: `.
- Add `sidebar: { order: N }` or `sidebar: { badge: Preview }` only where needed.

Writing:

- Document the Go version: the command is `taito-go` (it becomes `taito` when Taito CLI 1.x is retired, and only text about 1.x says `taito`), configuration is `taito.yaml`, and commands use flags (`taito-go database connect app --env dev`), not Taito CLI 1.x addresses (`db connect:dev`).
- Link to other pages with root-relative links without the base, such as `[Write taito.yaml](/guides/configure/write-taito-yaml/)`. `src/plugins/remark-base-links.mjs` adds the base, and the build fails on a broken link or anchor. Page-relative links are not checked, so avoid them (only the landing page uses them, for its hero and cards).
- Use Starlight components (`Steps`, `Tabs`, `Aside`, `CardGrid`) from `@astrojs/starlight/components`, and `sh` or `yaml` code blocks with a `title` for file contents.
- Explain a concept once, on its concept page, and link to it.

### Guide template

1. One-sentence summary.
2. **Before you start:** prerequisites and links to concepts.
3. **Steps:** numbered (`<Steps>`), with copy-ready commands.
4. **Expected result:** what the user should see.
5. **Variations:** per provider or environment, in `<Tabs>`.
6. **Troubleshooting:** symptoms and fixes.
7. **Related commands and settings.**

### Concept template

**What it is**, **why it exists**, **how it relates to other concepts** (with a diagram where useful), and **where to configure it**.

### Reference template (generated)

- Command: synopsis, description, arguments, options, environment selection, examples, legacy alias, the plugins and providers that implement it.
- Configuration: field table (name, type, required, default, description), validation rules, a complete example, and what each field exports to plugins.

## Agent features

- **llms.txt:** the build writes `llms.txt`, `llms-full.txt`, `llms-small.txt` and one file per custom set under `_llms-txt/` (`guides.txt`, `reference.txt`, `extending.txt`, `tutorial.txt`) with [starlight-llms-txt](https://github.com/delucis/starlight-llms-txt). Its `details` in [`astro.config.mjs`](astro.config.mjs) give agents the command-line rules and point them to the JSON Schemas, the CLI and configuration reference and the Markdown pages. The Contributing section is left out.
- **Markdown pages:** [`src/pages/[...slug].md.ts`](src/pages/[...slug].md.ts) serves every page as Markdown at `/<slug>.md` (`/index.md` for the landing page), with `title`, `description` and `url` front matter. It removes MDX imports and comments, turns Starlight components into plain Markdown, and makes links absolute; code blocks are left as they are.
- **Copy page:** [`src/components/PageTitle.astro`](src/components/PageTitle.astro) overrides Starlight's page title and adds **Copy page** (copies the Markdown) and **View as Markdown** under it. [`src/components/Head.astro`](src/components/Head.astro) adds a `<link rel="alternate" type="text/markdown">` to each page.
- **Schemas:** `public/schema/taito.schema.json` and `taito-plugin.schema.json` are generated by `make docs` and served at `/schema/`.
- **Agents guide:** [`guides/ai-agents.mdx`](src/content/docs/guides/ai-agents.mdx) has the discovery steps, safety rules and an `AGENTS.md` snippet for Taito projects. Keep it in step with the command-line rules when they change.
