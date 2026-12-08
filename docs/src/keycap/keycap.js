// taito keycap logo: framework-free SVG builders.
// Every function returns an SVG string. No DOM access, so it runs in the
// browser, in Node (SSR / build scripts) and inside any framework.
//
//   keycapSVG('green-on-graphite')            single key on its own plate
//   keycapSVG('wide', { legend: 'text' })     legend as live <text> (needs the Geist Pixel web font)
//   wordSVG('green', { interactive: true })   "taito" as five keys on one plate
//
// legend: 'outline' (default) draws the letters as vector paths taken from
// Geist Pixel, so the SVG needs no font. 'text' emits <text> elements that use
// the 'Geist Pixel' font-family; load fonts/GeistPixel-Regular.woff2 first.

import { GLYPHS, UNITS_PER_EM } from './glyphs.js';

// ---------- tokens ----------
export const BRAND = '#008C41';

// Cap colours: b = bottom wall (darkest), s = side/skirt, f = top face.
export const CAPS = {
  green: { b: '#004A25', s: '#006E35', f: '#008C41' },
  dark: { b: '#0B100D', s: '#1C2420', f: '#2C3731' },
  light: { b: '#9FD2B3', s: '#C9E9D5', f: '#F3FAF6' },
};

// Plate colours: t = plate top, k = plate thickness (offset shadow), h = switch housing under the cap.
export const PLATES = {
  graphite: { t: '#2A332E', k: '#151B18', h: '#0A0F0C' },
  green: { t: '#008C41', k: '#005C2B', h: '#00431F' },
};

// The six single-key variants. legend: 't' (letter), 'prompt' (>t), 'word' (taito on a wide key).
export const VARIANTS = {
  'green-on-graphite': { name: 'Green on graphite', cap: 'green', plate: 'graphite', legend: 't', ink: '#FFFFFF', sound: 'hi75-soft' },
  'dark-on-green': { name: 'Dark on green', cap: 'dark', plate: 'green', legend: 't', ink: '#FFFFFF', sound: 'halo-soft' },
  'light-on-green': { name: 'Light on green', cap: 'light', plate: 'green', legend: 't', ink: BRAND, sound: 'uhk-soft' },
  'prompt-on-green': { name: 'Prompt on green', cap: 'dark', plate: 'green', legend: 'prompt', ink: '#FFFFFF', accent: BRAND, sound: 'ergo-mx' },
  'wide': { name: 'Wide key', cap: 'dark', plate: 'green', legend: 'word', ink: '#FFFFFF', sound: 'hi75-space' },
  'tilted-prompt': { name: 'Tilted prompt', cap: 'green', plate: 'graphite', legend: 'prompt', ink: '#FFFFFF', accent: '#FFFFFF', sound: 'sd-clicky', tilt: -8 },
};

// Colour styles for the five-key "taito" word.
export const WORD_STYLES = {
  green: { name: 'Dark on green', cap: 'dark', plate: 'green', ink: '#FFFFFF' },
  graphite: { name: 'Green on graphite', cap: 'green', plate: 'graphite', ink: '#FFFFFF' },
  light: { name: 'Light on green', cap: 'light', plate: 'green', ink: BRAND },
};
export const WORD_SOUND = 'hi75-medium';

// Legend type scale (px in SVG user units).
export const TYPE = {
  family: "'Geist Pixel', ui-monospace, monospace",
  letter: { size: 88, baseline: 94, cx: 80 },   // single letter, centred on the square face
  prompt: { size: 76, baseline: 92, cx: 80 },   // ">t"
  wide: { size: 40, baseline: 71, cx: 110 },    // "taito" on the wide key
};

// ---------- primitives ----------
const R = (x, y, w, h, r, fill) => `<rect x="${x}" y="${y}" width="${w}" height="${h}" rx="${r}" fill="${fill}"/>`;

// Subtle bevel gleam: corner seams, a highlight on the face's top-left, a shade on its bottom-right.
const gleam = (o) => `<g fill="none" stroke-linecap="round">`
  + `<path d="${o.st}" stroke="#fff" stroke-opacity=".12" stroke-width="1"/>`
  + `<path d="${o.sb}" stroke="#000" stroke-opacity=".12" stroke-width="1"/>`
  + `<path d="${o.hi}" stroke="#fff" stroke-opacity=".18" stroke-width="2"/>`
  + `<path d="${o.sh}" stroke="#000" stroke-opacity=".08" stroke-width="2"/></g>`;

const GLEAM_SQUARE = gleam({ st: 'M27 15 L38 22 M133 15 L122 22', sb: 'M27 121 L38 104 M133 121 L122 104', hi: 'M40 42 L40 34 Q40 24 50 24 L58 24', sh: 'M120 86 L120 92 Q120 102 110 102 L104 102' });
const GLEAM_WIDE = gleam({ st: 'M26 14 L37 21 M194 14 L183 21', sb: 'M26 107 L37 94 M194 107 L183 94', hi: 'M40 39 L40 33 Q40 23 50 23 L58 23', sh: 'M180 75 L180 81 Q180 91 170 91 L164 91' });

const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

// ---------- legends ----------
// runs: [[text, fill], ...] laid out as one line, centred on cx.
function legend(runs, { size, baseline, cx }, mode) {
  if (mode === 'text') {
    const spans = runs.map(([t, fill]) => `<tspan fill="${fill}">${esc(t)}</tspan>`).join('');
    return `<text x="${cx}" y="${baseline}" text-anchor="middle" style="font-family:${TYPE.family};font-size:${size}px">${spans}</text>`;
  }
  const k = size / UNITS_PER_EM;
  const total = runs.reduce((w, [t]) => w + [...t].reduce((a, ch) => a + glyph(ch).adv, 0), 0) * k;
  let x = cx - total / 2;
  let out = '';
  for (const [t, fill] of runs) {
    let d = '';
    for (const ch of t) {
      const g = glyph(ch);
      if (g.d) d += `<path transform="translate(${r2(x)} ${baseline}) scale(${k})" d="${g.d}"/>`;
      x += g.adv * k;
    }
    out += `<g fill="${fill}">${d}</g>`;
  }
  return out;
}
const r2 = (n) => Math.round(n * 100) / 100;
function glyph(ch) {
  const g = GLYPHS[ch];
  if (!g) throw new Error(`No outlined glyph for "${ch}". Add it in scripts/build.mjs (GLYPH_SET) and rebuild.`);
  return g;
}

// ---------- shapes ----------
// Square cap in a 160×146 box: switch housing, then the cap group (bottom wall, side, face, gleam, legend).
// The cap group carries class="cap"; translate it by (5px, 7px) to press it (see keycap.css).
function squareKey(c, p, legendSVG, capAttrs = '') {
  return R(26, 16, 120, 130, 24, p.h)
    + `<g class="cap"${capAttrs}>${R(20, 8, 120, 130, 24, c.b)}${R(20, 8, 120, 120, 24, c.s)}${R(34, 18, 92, 90, 16, c.f)}${GLEAM_SQUARE}${legendSVG}</g>`;
}

const svgOpen = (viewBox, label, extra = '') =>
  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${viewBox}"${extra}${label ? ` role="img" aria-label="${esc(label)}"` : ' aria-hidden="true"'}>`
  + (label ? `<title>${esc(label)}</title>` : '');

/**
 * Single keycap on its own plate.
 * @param {string|object} variant  key of VARIANTS, or an object of the same shape
 * @param {{legend?: 'outline'|'text', label?: string|null}} [opts]
 *   label: accessible name (adds role="img" + <title>). Pass null for decorative use
 *   (e.g. inside a <button> that has its own aria-label). Default: "taito".
 */
export function keycapSVG(variant, { legend: mode = 'outline', label = 'taito' } = {}) {
  const v = typeof variant === 'string' ? VARIANTS[variant] : variant;
  if (!v) throw new Error(`Unknown keycap variant "${variant}". Known: ${Object.keys(VARIANTS).join(', ')}`);
  const c = CAPS[v.cap] || v.cap, p = PLATES[v.plate] || v.plate;

  if (v.legend === 'word') {
    const L = legend([['taito', v.ink]], TYPE.wide, mode);
    return svgOpen('0 0 242 156', label)
      + R(16, 34, 220, 116, 20, p.k) + R(10, 26, 220, 116, 20, p.t) + R(26, 16, 180, 114, 22, p.h)
      + `<g class="cap">${R(20, 8, 180, 114, 22, c.b)}${R(20, 8, 180, 105, 22, c.s)}${R(34, 17, 152, 80, 14, c.f)}${GLEAM_WIDE}${L}</g></svg>`;
  }

  const L = v.legend === 'prompt'
    ? legend([['>', v.accent || v.ink], ['t', v.ink]], TYPE.prompt, mode)
    : legend([[v.legend, v.ink]], TYPE.letter, mode);
  const body = R(16, 36, 146, 140, 20, p.k) + R(10, 28, 146, 140, 20, p.t) + squareKey(c, p, L);
  return v.tilt
    ? svgOpen('-12 -14 196 210', label) + `<g transform="rotate(${v.tilt} 86 92)">${body}</g></svg>`
    : svgOpen('0 0 172 182', label) + body + '</svg>';
}

/**
 * "taito" as five keycaps on one shared plate. viewBox 0 0 712 182.
 * @param {string|object} style  key of WORD_STYLES, or an object of the same shape
 * @param {{legend?: 'outline'|'text', interactive?: boolean, label?: string, letters?: string}} [opts]
 *   interactive: each cap becomes role="button" tabindex="0" data-index="i", ready for bindKeycap().
 */
export function wordSVG(style = 'green', { legend: mode = 'outline', interactive = false, label = 'taito', letters = 'taito' } = {}) {
  const s = typeof style === 'string' ? WORD_STYLES[style] : style;
  if (!s) throw new Error(`Unknown word style "${style}". Known: ${Object.keys(WORD_STYLES).join(', ')}`);
  const c = CAPS[s.cap] || s.cap, p = PLATES[s.plate] || s.plate;
  const chars = [...letters];
  const W = 136 * (chars.length - 1) + 146; // plate width grows with letter count (690 for 5)
  const caps = chars.map((ch, i) => {
    const attrs = interactive
      ? ` data-index="${i}" role="button" tabindex="0" aria-label="Key ${esc(ch.toUpperCase())}, letter ${i + 1} of ${chars.length}"`
      : '';
    return `<g transform="translate(${i * 136} 0)">${squareKey(c, p, legend([[ch, s.ink]], TYPE.letter, mode), attrs)}</g>`;
  }).join('');
  const open = interactive
    ? `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W + 22} 182" role="group" aria-label="${esc(label)}">`
    : svgOpen(`0 0 ${W + 22} 182`, label);
  return open + R(16, 36, W, 140, 20, p.k) + R(10, 28, W, 140, 20, p.t) + caps + '</svg>';
}
