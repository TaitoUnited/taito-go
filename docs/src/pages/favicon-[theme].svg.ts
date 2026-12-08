// Serves the favicons: the "t" keycap with light caps for a light OS theme
// (/favicon-light.svg) and with dark caps for a dark one (/favicon-dark.svg).
// src/components/Head.astro links them.
import type { APIRoute, GetStaticPaths } from 'astro';

import { keycapSVG } from '../keycap/keycap.js';

export const prerender = true;

const VARIANTS = { light: 'light-on-green', dark: 'dark-on-green' };

export const getStaticPaths = (() =>
  Object.entries(VARIANTS).map(([theme, variant]) => ({
    params: { theme },
    props: { variant },
  }))) satisfies GetStaticPaths;

export const GET: APIRoute<{ variant: string }> = ({ props }) => {
  // The key is 172 by 182 units; a favicon is square.
  const svg = keycapSVG(props.variant, { label: null }).replace(
    'viewBox="0 0 172 182"',
    'viewBox="-5 0 182 182"'
  );

  return new Response(svg, {
    headers: { 'Content-Type': 'image/svg+xml; charset=utf-8' },
  });
};
