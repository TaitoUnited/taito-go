// Prefixes root-relative Markdown links with the site base, so pages can link
// to `/guides/…/` and still work when the site is hosted under another base.
// starlight-links-validator runs after this and checks the prefixed links.

/** @param {{ base: string }} options */
export default function remarkBaseLinks({ base }) {
  const prefix = base.replace(/\/$/, '');
  if (!prefix) return () => {};

  /** @param {any} node */
  const visit = (node) => {
    if (
      (node.type === 'link' || node.type === 'definition') &&
      typeof node.url === 'string' &&
      node.url.startsWith('/') &&
      !node.url.startsWith('//') &&
      node.url !== prefix &&
      !node.url.startsWith(`${prefix}/`)
    ) {
      node.url = prefix + node.url;
    }
    if (Array.isArray(node.children)) node.children.forEach(visit);
  };

  return visit;
}
