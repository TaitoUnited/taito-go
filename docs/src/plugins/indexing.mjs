// Keeps the site out of search engines until it is opened up.
//
// DOCS_INDEXING (`off` by default, `on` to allow indexing) is read at build
// time. When it is off:
//
// - every HTML page carries `<meta name="robots" content="noindex, nofollow,
//   noarchive">`, added by src/components/Head.astro, which also drops the
//   canonical link, `og:url` and the sitemap link;
// - no sitemap is generated (noSitemap below stops Starlight from adding
//   @astrojs/sitemap);
// - robots.txt blocks every crawler except the search engines that honour the
//   robots meta tag, which must be able to fetch a page to see its noindex.
//
// A robots.txt counts only at the root of a host, and the GitHub Pages site
// lives under /taito-go/, so there the meta tag is what keeps the pages out
// of search results; robots.txt takes effect only if the site is served from
// the root of a host. When the build is done, the integration checks every
// built HTML page and the sitemap, and fails the build if they do not match
// the setting.

import { readdir, readFile, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROBOTS_CONTENT = 'noindex, nofollow, noarchive';
// Astro writes the tag as `<meta name="robots" content="…"/>`.
const ROBOTS_META = new RegExp(
  `<meta name="robots" content="${ROBOTS_CONTENT}"\\s*/?>`
);

/**
 * Reads DOCS_INDEXING: true for `on`, false for `off` or unset.
 * @param {string | undefined} value
 */
export function docsIndexing(value) {
  const setting = (value ?? '').trim().toLowerCase();

  if (setting === 'on') return true;
  if (setting === '' || setting === 'off') return false;

  throw new Error(`DOCS_INDEXING must be "on" or "off", not "${value}"`);
}

/**
 * An integration with the name of @astrojs/sitemap that does nothing.
 * Starlight adds the sitemap integration only when no integration has that
 * name.
 * @returns {import('astro').AstroIntegration}
 */
export function noSitemap() {
  return { name: '@astrojs/sitemap', hooks: {} };
}

/**
 * @param {boolean} indexing
 * @param {string} siteUrl Absolute URL of the docs root, ending in `/`.
 */
function robotsTxt(indexing, siteUrl) {
  if (indexing) {
    return [
      'User-agent: *',
      'Allow: /',
      '',
      `Sitemap: ${siteUrl}sitemap-index.xml`,
      '',
    ].join('\n');
  }

  return [
    '# The site is hidden while DOCS_INDEXING is off. Every page carries',
    '# <meta name="robots" content="noindex, nofollow, noarchive">.',
    '#',
    '# Search engines that honour that tag may fetch the pages, so that they',
    '# see it: a page blocked here can still be listed by its address when',
    '# another site links to it. Every other crawler is blocked, including',
    '# the AI crawlers that read only this file.',
    'User-agent: Googlebot',
    'User-agent: Bingbot',
    'User-agent: Applebot',
    'Allow: /',
    '',
    '# Tokens that control AI use of what the crawlers above fetch.',
    'User-agent: Google-Extended',
    'User-agent: Applebot-Extended',
    'Disallow: /',
    '',
    'User-agent: *',
    'Disallow: /',
    '',
  ].join('\n');
}

/** @param {string} dir */
async function files(dir) {
  const entries = await readdir(dir, { recursive: true, withFileTypes: true });

  return entries
    .filter((entry) => entry.isFile())
    .map((entry) => join(entry.parentPath, entry.name));
}

/**
 * Checks the built site against the setting and returns what is wrong.
 * @param {string} dir The build output directory.
 * @param {boolean} indexing
 */
export async function checkIndexing(dir, indexing) {
  // Paths relative to dir.
  const all = (await files(dir)).map((file) => file.slice(dir.length + 1));
  const pages = all.filter((file) => file.endsWith('.html'));
  const sitemaps = all.filter((file) => /^sitemap.*\.xml$/.test(file));
  const problems = [];
  let tagged = 0;

  for (const page of pages) {
    const html = await readFile(join(dir, page), 'utf8');

    // A redirect of astro.config.mjs is a page of Astro's own, which always
    // has a plain noindex and a canonical link to its destination.
    if (/^<!doctype html><title>Redirecting to: /i.test(html)) continue;

    const hasTag = ROBOTS_META.test(html);

    if (hasTag) tagged++;

    if (indexing && /<meta name="robots"[^>]*noindex/.test(html)) {
      problems.push(`${page} has a noindex robots meta tag`);
    }

    if (!indexing && !hasTag) {
      problems.push(`${page} lacks the robots meta tag "${ROBOTS_CONTENT}"`);
    }

    if (!indexing && html.includes('rel="sitemap"')) {
      problems.push(`${page} links to a sitemap`);
    }
  }

  if (pages.length === 0) problems.push('no HTML pages were built');
  if (!indexing && sitemaps.length > 0) {
    problems.push(`a sitemap exists: ${sitemaps.join(', ')}`);
  }
  if (indexing && !all.includes('sitemap-index.xml')) {
    problems.push('sitemap-index.xml is missing');
  }

  return { pages: pages.length, tagged, sitemaps: sitemaps.length, problems };
}

/**
 * Writes robots.txt and checks the built site when the build is done. Put it
 * after Starlight in `integrations`, so that it runs after the sitemap.
 * @param {{ indexing: boolean, siteUrl: string }} options
 * @returns {import('astro').AstroIntegration}
 */
export function indexingIntegration({ indexing, siteUrl }) {
  return {
    name: 'taito-docs-indexing',
    hooks: {
      'astro:config:setup': ({ updateConfig }) => {
        updateConfig({
          vite: {
            define: {
              'import.meta.env.DOCS_INDEXING': JSON.stringify(
                indexing ? 'on' : 'off'
              ),
            },
          },
        });
      },
      'astro:build:done': async ({ dir, logger }) => {
        const out = fileURLToPath(dir).replace(/\/$/, '');

        await writeFile(join(out, 'robots.txt'), robotsTxt(indexing, siteUrl));

        const result = await checkIndexing(out, indexing);
        const summary = `indexing ${indexing ? 'on' : 'off'}: ${result.tagged} of ${result.pages} pages have the noindex tag, ${result.sitemaps} sitemap files`;

        if (result.problems.length > 0) {
          throw new Error(`${summary}\n${result.problems.join('\n')}`);
        }

        logger.info(summary);
      },
    },
  };
}
