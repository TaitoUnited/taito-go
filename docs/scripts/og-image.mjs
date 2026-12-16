// Writes the page that public/og.png, the image of link previews, is a
// screenshot of. Run it in docs/ and take the screenshot at 1200 by 630:
//
//   node scripts/og-image.mjs > /tmp/og.html
//   chrome --headless --hide-scrollbars --force-device-scale-factor=1 \
//     --allow-file-access-from-files --window-size=1200,630 \
//     --screenshot=public/og.png file:///tmp/og.html
//
// The fonts and the key come from the site: Geist and Geist Pixel from
// node_modules, the key from src/keycap.
import { fileURLToPath } from 'node:url';

import { GLYPHS, UNITS_PER_EM } from '../src/keycap/glyphs.js';
import { keycapSVG } from '../src/keycap/keycap.js';

const docs = fileURLToPath(new URL('..', import.meta.url));
const font = (path) => `file://${docs}node_modules/${path}`;

const DARK = '#18211c';
const CHEVRON_SIZE = 76;
const SHRINK = 0.8;

// The key alone, without its plate and the housing under the cap, with a
// dark chevron that is smaller than the letter and centred where it was.
const key = keycapSVG({
  cap: 'green',
  plate: 'graphite',
  legend: 'prompt',
  ink: '#FFFFFF',
  accent: DARK,
  tilt: -8,
})
  .replace(/(<g transform="[^"]*">)(?:<rect[^>]*\/>){3}/, '$1')
  .replace(
    new RegExp(
      `(<g fill="${DARK}"><path transform=")translate\\(([\\d.-]+) ([\\d.-]+)\\) scale\\(([\\d.]+)\\)`
    ),
    (_, open, x, y, scale) => {
      const advance = GLYPHS['>'].adv * scale;
      const size = UNITS_PER_EM * scale;
      const left = Number(x) + (advance * (1 - SHRINK)) / 2;
      const baseline = Number(y) - size * 0.42 * (1 - SHRINK);

      return `${open}translate(${left.toFixed(2)} ${baseline.toFixed(2)}) scale(${(scale * SHRINK).toFixed(5)})`;
    }
  );

if (
  !key.includes(`scale(${((CHEVRON_SIZE / UNITS_PER_EM) * SHRINK).toFixed(5)})`)
) {
  throw new Error('the chevron of the key was not found');
}

const commands = [
  'start',
  'db connect:dev',
  'logs:prod server',
  'status:prod',
  'open app:prod',
];

const css = `
@font-face{font-family:'Geist';src:url('${font('@fontsource-variable/geist/files/geist-latin-wght-normal.woff2')}') format('woff2');font-weight:100 900}
@font-face{font-family:'Geist Pixel';src:url('${font('@fontsource/geist-pixel/files/geist-pixel-latin-400-normal.woff2')}') format('woff2')}
*{box-sizing:border-box;margin:0}
html,body{width:1200px;height:630px;overflow:hidden}
body{font-family:'Geist',sans-serif;-webkit-font-smoothing:antialiased;position:relative;background:#121915;color:#e8f0eb;display:grid;grid-template-columns:1fr 560px;gap:44px;padding:70px 76px 70px 64px;align-items:center}
svg{display:block;overflow:visible}
.dots{position:absolute;inset:0;background-image:radial-gradient(#1e2a24 1.5px,transparent 1.5px);background-size:30px 30px}
.glow{position:absolute;inset:0;background:radial-gradient(50% 70% at 85% 50%,rgba(0,140,65,.22),transparent 70%)}
.text{position:relative;display:flex;flex-direction:column;gap:32px}
.name{font-family:'Geist Pixel',monospace;font-size:104px;line-height:1;color:#fff;white-space:nowrap;word-spacing:-.14em}
.name span{color:#2fc777}
h1{font-size:46px;line-height:1.12;font-weight:650;letter-spacing:-.025em}
p{font-size:25px;color:#84958b;line-height:1.35}
.window{position:relative}
.terminal{background:#18211c;border:1.5px solid #2f3e36;border-radius:16px;box-shadow:0 30px 60px rgba(0,0,0,.45);overflow:hidden}
.bar{display:flex;gap:9px;padding:16px 18px;border-bottom:1.5px solid #2f3e36}
.bar i{width:13px;height:13px;border-radius:50%;background:#2f3e36}
.lines{font-family:ui-monospace,'SF Mono',Menlo,monospace;padding:26px 30px 32px;font-size:25px;line-height:1.95;color:#bcc8c1;white-space:nowrap}
.lines b{color:#fff;font-weight:500}
.lines span{color:#2fc777}
.key{position:absolute;width:218px;right:-62px;top:-96px;filter:drop-shadow(0 18px 28px rgba(0,0,0,.55))}
`;

const lines = commands
  .map((command) => `<div><span>$</span> taito-go <b>${command}</b></div>`)
  .join('');

process.stdout
  .write(`<!doctype html><meta charset="utf-8"><style>${css}</style><body>
<div class="dots"></div><div class="glow"></div>
<div class="text">
  <div class="name">Taito <span>Go</span></div>
  <h1>One set of commands for every project</h1>
  <p>Run, inspect and deploy on your computer and in the cloud, from one taito.yaml.</p>
</div>
<div class="window">
  <div class="terminal"><div class="bar"><i></i><i></i><i></i></div><div class="lines">${lines}</div></div>
  <div class="key">${key}</div>
</div>
`);
