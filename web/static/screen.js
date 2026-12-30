// screen.js — this browser's layout and size, and display-scale detection.
//
// Two keys in localStorage say how this browser looks: iso_scale (the layout,
// html[data-scale] = desktop / large / tv) with iso_scale_manual='1' when a
// person picked it, and iso_scale_size (70…150, percent, in steps of 10; unset
// means 100) for --ui-size, which multiplies every scale. A third, iso_accent,
// is the accent colour (html[data-accent], app.css; unset means peach).
// layout.html's boot script applies them before the first paint; this file
// changes them.
//
// Detection: with no manual pick, ask the server which display this window
// sits on (/display/scale, answered from the display's physical size only in
// app mode, where the browser is on the server's own machine). Re-asked on
// turbo:load only when the window has moved (dragged to another display). A
// server that cannot detect (server mode) says so, and an Auto browser then
// takes the desktop layout instead of keeping a cached one nobody chose.
//
// Settings → This screen (#this-screen): layout, size and colour buttons, plus what
// Hespera sees — the window, the screen, the text size, the detected layout
// and, for a browser on the server's own machine, its connected screens.
// Text is set with textContent only.
(() => {
  'use strict';
  if (window.__hesperaScale) return;
  window.__hesperaScale = true;

  const root = document.documentElement;
  const NAME = { desktop: 'Desktop', large: 'Large', tv: 'TV' };
  const MIN = 70, MAX = 150, STEP = 10;

  const get = (k) => { try { return localStorage.getItem(k); } catch (_) { return null; } };
  const set = (k, v) => { try { localStorage.setItem(k, v); } catch (_) {} };
  const del = (k) => { try { localStorage.removeItem(k); } catch (_) {} };

  const okSize = (n) => Number.isInteger(n) && n >= MIN && n <= MAX && n % STEP === 0;
  const size = () => { const n = Number(get('iso_scale_size')); return okSize(n) ? n : 100; };
  const manual = () => get('iso_scale_manual') === '1';
  const layout = () => (manual() ? (NAME[get('iso_scale')] ? get('iso_scale') : 'desktop') : 'auto');
  const shown = () => (NAME[root.getAttribute('data-scale')] ? root.getAttribute('data-scale') : 'desktop');

  // The server's last answer for this window: { cls, detects } or null.
  let detected = null;
  let lastOrigin = null;

  async function ask() {
    const res = await fetch('/display/scale?x=' + window.screenX + '&y=' + window.screenY);
    if (!res.ok) return null;
    const d = await res.json();
    // A missing detects field reads as true: keep the cached class.
    detected = { cls: NAME[d.class] ? d.class : '', detects: d.detects !== false };
    return detected;
  }

  async function detect(force) {
    try {
      if (manual()) return;
      const key = window.screenX + ',' + window.screenY;
      if (!force && key === lastOrigin) return;
      lastOrigin = key;
      const d = await ask();
      if (!d || manual()) return;
      if (d.cls) {
        set('iso_scale', d.cls);
        root.setAttribute('data-scale', d.cls);
      } else if (!d.detects) {
        // Nothing here can measure this screen: the desktop layout, honestly.
        del('iso_scale');
        root.removeAttribute('data-scale');
      } // else a momentary unknown: keep what is cached
      render();
    } catch (_) {}
  }

  function setLayout(v) {
    if (v === 'auto') {
      del('iso_scale_manual');
      render();
      detect(true); // the layout changes when the answer arrives, not before
    } else if (NAME[v]) {
      set('iso_scale', v);
      set('iso_scale_manual', '1');
      root.setAttribute('data-scale', v);
      render();
    }
  }

  function setSize(step) {
    const cur = size();
    const n = step === 0 ? 100 : Math.min(MAX, Math.max(MIN, cur + step * STEP));
    if (n === cur) return;
    if (n === 100) {
      del('iso_scale_size');
      root.style.removeProperty('--ui-size');
    } else {
      set('iso_scale_size', String(n));
      root.style.setProperty('--ui-size', String(n / 100));
    }
    render();
  }

  // Peach is :root's own colour, so it is stored as nothing at all.
  const accent = () => root.getAttribute('data-accent') || 'peach';
  function setAccent(name) {
    if (name === 'peach') {
      del('iso_accent');
      root.removeAttribute('data-accent');
    } else {
      set('iso_accent', name);
      root.setAttribute('data-accent', name);
    }
    render();
  }

  function layoutStatus() {
    const lay = layout();
    if (lay !== 'auto') return NAME[lay] + ' layout, chosen on this browser. Auto lets Hespera pick.';
    if (!detected) return 'Auto: checking this screen…';
    if (detected.cls) return 'Auto: the ' + NAME[detected.cls] + " layout, picked from this screen's size.";
    if (!detected.detects) {
      return 'Auto: Hespera can measure a screen only in its own app window, so this browser uses the desktop layout. Pick one below to change it.';
    }
    return "Auto: this screen didn't report its size, so the layout stays " + NAME[shown()] + '.';
  }

  function detectedText() {
    if (!detected) return 'checking…';
    if (detected.cls) return NAME[detected.cls];
    if (!detected.detects) return 'Not measured. Hespera measures the screen only in its own app window.';
    return "Not known. The screen didn't report its size.";
  }

  function setText(el, key, text) {
    const n = el.querySelector('[data-screen="' + key + '"]');
    if (n) n.textContent = text;
  }

  function render() {
    const el = document.getElementById('this-screen');
    if (!el) return;
    const lay = layout();
    el.querySelectorAll('[data-screen-layout]').forEach((b) => {
      const v = b.dataset.screenLayout;
      b.setAttribute('aria-pressed', String(v === lay));
      const mark = b.querySelector('.this-screen-mark');
      if (mark) mark.textContent = detected && detected.cls === v ? '(detected)' : '';
    });
    el.querySelectorAll('[data-screen-accent]').forEach((b) => {
      b.setAttribute('aria-pressed', String(b.dataset.screenAccent === accent()));
    });
    const n = size();
    setText(el, 'size', n + '%');
    // aria-disabled, not disabled: a disabled button drops the remote's focus.
    el.querySelectorAll('[data-screen-size]').forEach((b) => {
      const step = Number(b.dataset.screenSize);
      const dead = (step < 0 && n <= MIN) || (step > 0 && n >= MAX) || (step === 0 && n === 100);
      b.setAttribute('aria-disabled', String(dead));
    });
    setText(el, 'layout-status', layoutStatus());
    setText(el, 'window', window.innerWidth + ' × ' + window.innerHeight);
    const dpr = window.devicePixelRatio || 1;
    const sw = window.screen ? window.screen.width : 0;
    const sh = window.screen ? window.screen.height : 0;
    let scr = sw + ' × ' + sh;
    if (dpr !== 1) scr += ' at ' + Math.round(dpr * 100) / 100 + '× (' + Math.round(sw * dpr) + ' × ' + Math.round(sh * dpr) + ' pixels)';
    setText(el, 'screen', scr);
    const px = parseFloat(window.getComputedStyle(root).fontSize);
    setText(el, 'text', (px ? Math.round(px * 10) / 10 + ' px, ' : '') + NAME[shown()] + ' layout at ' + n + '%');
    setText(el, 'detected', detectedText());
  }

  async function loadScreens(list) {
    try {
      const res = await fetch('/display/screens');
      if (!res.ok) throw new Error('http ' + res.status);
      const d = await res.json();
      const items = (d.screens || []).map((s) => {
        let t = s.name + ': ' + s.inches + '″';
        if (s.width && s.height) t += ', ' + s.width + ' × ' + s.height;
        return t;
      });
      if (!items.length) items.push('None reported.');
      list.replaceChildren(...items.map((t) => {
        const li = document.createElement('li');
        li.textContent = t;
        return li;
      }));
    } catch (_) {
      const li = document.createElement('li');
      li.textContent = "Couldn't list this computer's screens.";
      list.replaceChildren(li);
    }
  }

  function load(el) {
    if (el.dataset.loaded) return; // once per rendered card
    el.dataset.loaded = '1';
    // Asked even under a manual pick, so the card can mark what Auto would choose.
    ask().then(render, render);
    const list = el.querySelector('[data-screen="screens"]');
    if (list) loadScreens(list);
  }

  function init() {
    const el = document.getElementById('this-screen');
    if (el) {
      render();
      const card = el.closest('details');
      if (!card || card.open) load(el); // deep-linked open (?open=screen)
      else card.addEventListener('toggle', () => { if (card.open) load(el); });
    }
    detect(false);
  }

  document.addEventListener('click', (e) => {
    const t = e.target.closest && e.target.closest('#this-screen [data-screen-layout], #this-screen [data-screen-size], #this-screen [data-screen-accent]');
    if (!t || t.getAttribute('aria-disabled') === 'true') return;
    if (t.dataset.screenLayout) setLayout(t.dataset.screenLayout);
    else if (t.dataset.screenAccent) setAccent(t.dataset.screenAccent);
    else setSize(Number(t.dataset.screenSize));
  });

  let pending = false;
  window.addEventListener('resize', () => {
    if (pending) return;
    pending = true;
    window.requestAnimationFrame(() => { pending = false; render(); });
  });

  document.addEventListener('turbo:load', init);
  init();
})();
