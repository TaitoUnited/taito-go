// Press behaviour + sound for taito keycaps.
// Depends on the `button-sounds` npm package (MIT, Josh W. Comeau):
//   npm install button-sounds
// Without a bundler, map the bare specifier with an import map (see playground/index.html).

import { press, release, load, setPath } from 'button-sounds';

export { setPath as setSoundPath, load as preloadSound };

let muted = false;
export const setMuted = (m) => { muted = !!m; };
export const isMuted = () => muted;

/**
 * Make one keycap pressable.
 * @param {Element} el  the focusable element the user presses: a <button class="keycap">
 *   wrapping the SVG, or a <g class="cap" tabindex="0"> inside an interactive word SVG.
 * @param {object} [o]
 * @param {string} [o.sound='hi75-soft']     button-sounds sound name (bundled: see sounds/)
 * @param {number} [o.volume=0.4]            0–1. Keep UI sounds quiet (0.25–0.5).
 * @param {number} [o.pitchSpread=0.06]      random playbackRate ± spread per press, so repeats don't sound identical
 * @param {(n:number)=>void} [o.onPress]     called with the running press count
 * @returns {{press():void, release():void, set(o:object):void, destroy():void}}
 */
export function bindKeycap(el, o = {}) {
  const opt = { sound: 'hi75-soft', volume: 0.4, pitchSpread: 0.06, ...o };
  const cap = el.matches('.cap') ? el : el.querySelector('.cap');
  const ac = new AbortController();
  const on = (t, type, fn, extra) => t.addEventListener(type, fn, { signal: ac.signal, ...extra });
  let down = false, count = 0;

  const sndOpts = () => {
    const v = opt.pitchSpread;
    return { volume: opt.volume, playbackRate: 1 - v + Math.random() * 2 * v };
  };
  const api = {
    press() {
      if (down) return;
      down = true;
      cap?.classList.add('down');
      opt.onPress?.(++count);
      if (!muted) try { press(opt.sound, sndOpts()); } catch {}
    },
    release() {
      if (!down) return;
      down = false;
      cap?.classList.remove('down');
      if (!muted) try { release(opt.sound, sndOpts()); } catch {}
    },
    set(next) {
      Object.assign(opt, next);
      if (next.sound) load(next.sound);
    },
    destroy() { api.release(); ac.abort(); },
  };

  on(el, 'pointerdown', (e) => {
    if (e.button !== 0) return;
    api.press();
    on(window, 'pointerup', api.release, { once: true });
    on(window, 'pointercancel', api.release, { once: true });
  });
  on(el, 'keydown', (e) => {
    if ((e.key === ' ' || e.key === 'Enter') && !e.repeat) { e.preventDefault(); e.stopPropagation(); api.press(); }
  });
  on(el, 'keyup', (e) => { if (e.key === ' ' || e.key === 'Enter') api.release(); });
  on(el, 'blur', api.release);
  on(el, 'click', (e) => e.preventDefault());
  on(window, 'blur', api.release);

  load(opt.sound);
  return api;
}

/**
 * Bind every cap of an interactive word SVG (wordSVG(style, { interactive: true })).
 * Returns one controller per letter, in order.
 */
export function bindWord(container, o = {}) {
  return [...container.querySelectorAll('.cap[data-index]')].map((cap) => bindKeycap(cap, { sound: 'hi75-medium', ...o }));
}
