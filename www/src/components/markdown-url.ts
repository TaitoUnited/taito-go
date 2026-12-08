/** The URL of the Markdown version of a docs page, served by src/pages/[...slug].md.ts. */
export function markdownUrl(entryId: string): string {
  const base = import.meta.env.BASE_URL.replace(/\/$/, '');
  return `${base}/${entryId}.md`;
}
