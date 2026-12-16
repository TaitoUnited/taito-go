// Serves the Markdown source of every docs page at /<slug>.md (/index.md for
// the landing page), for agents and for the "Copy page" button. MDX imports
// and comments are removed, Starlight components become plain Markdown, and
// root-relative links become absolute URLs.
import type { APIRoute, GetStaticPaths } from 'astro';
import { getCollection, type CollectionEntry } from 'astro:content';

export const prerender = true;

type DocsEntry = CollectionEntry<'docs'>;

export const getStaticPaths = (async () => {
  const entries = await getCollection('docs');
  return entries.map((entry) => ({
    params: { slug: entry.id },
    props: { entry },
  }));
}) satisfies GetStaticPaths;

export const GET: APIRoute<{ entry: DocsEntry }> = ({ props, site }) => {
  const { entry } = props;
  const base = import.meta.env.BASE_URL.replace(/\/$/, '');
  const origin = (site ?? new URL('http://localhost')).origin;
  const pageUrl = new URL(
    `${base}/${entry.id === 'index' ? '' : `${entry.id}/`}`,
    origin
  );

  const body = toMarkdown(entry.body ?? '', { base, origin, pageUrl });
  const frontMatter = [
    '---',
    `title: ${JSON.stringify(entry.data.title)}`,
    entry.data.description
      ? `description: ${JSON.stringify(entry.data.description)}`
      : undefined,
    `url: ${pageUrl.href}`,
    '---',
  ]
    .filter((line) => line !== undefined)
    .join('\n');

  return new Response(
    `${frontMatter}\n\n# ${entry.data.title}\n\n${body.trim()}\n`,
    { headers: { 'Content-Type': 'text/markdown; charset=utf-8' } }
  );
};

interface LinkContext {
  base: string;
  origin: string;
  pageUrl: URL;
}

interface CodeBlock {
  indent: number;
  lines: string[];
}

/**
 * Converts an MDX page body to plain Markdown. Code blocks are replaced by
 * placeholder lines while the rest is converted, so that their contents stay
 * as they are; they only follow the indentation of their placeholder.
 */
function toMarkdown(source: string, context: LinkContext): string {
  const prose: string[] = [];
  const blocks: CodeBlock[] = [];
  let block: CodeBlock | undefined;
  let fence = '';

  for (const line of source.split('\n')) {
    const match = /^([ \t]*)(`{3,}|~{3,})/.exec(line);
    if (block) {
      block.lines.push(line);
      const marker = match?.[2];
      if (marker && marker[0] === fence[0] && marker.length >= fence.length) {
        block = undefined;
      }
    } else if (match) {
      fence = match[2];
      block = { indent: match[1].length, lines: [line] };
      prose.push(`${match[1]}\uE000${blocks.length}\uE000`);
      blocks.push(block);
    } else {
      prose.push(line);
    }
  }

  return convertProse(prose.join('\n'), context)
    .replace(/^([ \t]*)\uE000(\d+)\uE000$/gm, (_, indent: string, index) => {
      const { indent: original, lines } = blocks[Number(index)];
      const shift = indent.length - original;
      return lines
        .map((line) =>
          shift >= 0
            ? ' '.repeat(shift) + line
            : line.replace(new RegExp(`^[ \\t]{0,${-shift}}`), '')
        )
        .join('\n');
    })
    .replace(/\n{3,}/g, '\n\n');
}

/** Converts MDX outside code blocks. */
function convertProse(text: string, context: LinkContext): string {
  return (
    text
      // MDX imports, exports and comments
      .replace(/^import\s.+?from\s+['"][^'"]+['"];?[ \t]*$/gm, '')
      .replace(/^export\s.+$/gm, '')
      .replace(/\{\/\*[\s\S]*?\*\/\}/g, '')
      // A figure becomes its caption, which says what the diagram shows.
      .replace(
        /^([ \t]*)<Figure\b([^>]*)>[\s\S]*?^[ \t]*<\/Figure>[ \t]*$/gm,
        (_, indent: string, attributes: string) =>
          `${indent}_Diagram: ${attribute(attributes, 'caption') ?? ''}_`
      )
      // A terminal sample becomes a text block with the plain output.
      .replace(
        /^([ \t]*)<Terminal\b([^>]*)\/>[ \t]*$/gm,
        (_, indent: string, attributes: string) => {
          const output = sample(attribute(attributes, 'sample') ?? '');
          return ['```text', ...output.split('\n'), '```']
            .map((line) => indent + line)
            .join('\n');
        }
      )
      // Link cards become list items; cards and asides keep their title.
      .replace(/<LinkCard\b([\s\S]*?)\/>/g, (_, attributes: string) => {
        const title = attribute(attributes, 'title') ?? '';
        const href = resolveHref(attribute(attributes, 'href') ?? '', context);
        const description = attribute(attributes, 'description');
        return `- [${title}](${href})${description ? `: ${description}` : ''}`;
      })
      // Cards, asides and tab items keep their title or label as a bold line,
      // and their content loses the indentation of the JSX nesting.
      .replace(
        /^([ \t]*)<(Aside|Card|TabItem)\b([^>]*)>([\s\S]*?)^[ \t]*<\/\2>[ \t]*$/gm,
        (_, indent: string, name: string, attributes: string, inner: string) =>
          `${indent}${heading(name, attributes)}\n\n${reindent(inner, indent)}\n`
      )
      // The box of a command and its aliases in the command reference
      .replace(
        /^<CommandAlias command=\{(".*?")\} aliases=\{(\[.*\])\} \/>$/gm,
        (_, command: string, aliases: string) =>
          `\`\`\`sh\n${JSON.parse(command)}\n\`\`\`\n\nAlias: ${(
            JSON.parse(aliases) as string[]
          )
            .map((alias) => `\`${alias}\``)
            .join(
              ' or '
            )}. See [Command aliases](/reference/cli/command-aliases/).`
      )
      // Wrapper components without content of their own
      .replace(
        /^[ \t]*<\/?(Steps|Tabs|TabItem|CardGrid|Card|Aside|FileTree)\b[^>]*>[ \t]*$/gm,
        ''
      )
      .replace(
        /<\/?(Steps|Tabs|TabItem|CardGrid|Card|Aside|FileTree)\b[^>]*>/g,
        ''
      )
      // Root-relative and page-relative links become absolute.
      .replace(
        /\]\(([^)\s]+)\)/g,
        (_, href: string) => `](${resolveHref(href, context)})`
      )
      .replace(/[ \t]+$/gm, '')
  );
}

const samples = import.meta.glob<string>('../samples/*.ansi', {
  query: '?raw',
  import: 'default',
  eager: true,
});

/** Returns a terminal sample without its escape codes. */
function sample(name: string): string {
  const source = samples[`../samples/${name}.ansi`] ?? '';
  const codes = new RegExp(`${String.fromCharCode(27)}\\[[0-9;]*m`, 'g');
  const [command, ...output] = source
    .replace(codes, '')
    .replace(/\n$/, '')
    .split('\n');
  // An empty line sets the command apart from what it printed, as in the
  // Terminal component.
  while (output.length > 0 && output[0].trim() === '') output.shift();
  return output.length > 0 ? `${command}\n\n${output.join('\n')}` : command;
}

function heading(name: string, attributes: string): string {
  if (name === 'Aside') {
    const type = attribute(attributes, 'type') ?? 'note';
    const title =
      attribute(attributes, 'title') ??
      type.charAt(0).toUpperCase() + type.slice(1);
    return `**${title}:**`;
  }
  const title = attribute(attributes, name === 'TabItem' ? 'label' : 'title');
  return title ? `**${title}${name === 'TabItem' ? ':' : ''}**` : '';
}

/** Removes the common indentation of text and indents it with indent instead. */
function reindent(text: string, indent: string): string {
  const lines = text.replace(/^\n+|\s+$/g, '').split('\n');
  const common = Math.min(
    ...lines
      .filter((line) => line.trim() !== '')
      .map((line) => /^[ \t]*/.exec(line)?.[0].length ?? 0)
  );
  return lines
    .map((line) => (line.trim() === '' ? '' : indent + line.slice(common)))
    .join('\n');
}

function attribute(attributes: string, name: string): string | undefined {
  const match = new RegExp(`\\b${name}=(?:"([^"]*)"|'([^']*)')`).exec(
    attributes
  );
  return match ? (match[1] ?? match[2]) : undefined;
}

function resolveHref(href: string, { base, origin, pageUrl }: LinkContext) {
  if (/^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith('#')) return href;
  if (href.startsWith('//')) return href;
  if (href.startsWith('/')) {
    const path =
      base && (href === base || href.startsWith(`${base}/`))
        ? href
        : `${base}${href}`;
    return new URL(path, origin).href;
  }
  return new URL(href, pageUrl).href;
}
