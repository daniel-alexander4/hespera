// Tests for this browser's layout and size: layout.html's boot script (run as
// shipped, taken out of the template) and web/static/screen.js (detection and
// the Settings → This screen card).

const { test } = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');
const { loadController, makeFetch, flush } = require('./harness');

// ---- the boot script in layout.html's <head> ----

const LAYOUT = fs.readFileSync(path.join(__dirname, '..', '..', 'web', 'templates', 'layout.html'), 'utf8');
const BOOT = (() => {
  const m = LAYOUT.match(/<script>\s*(\(\(\) => \{\s*try \{\s*\/\/ Display scale and size[\s\S]*?)<\/script>/);
  if (!m) throw new Error('boot script not found in layout.html');
  return m[1];
})();

function boot(url, storage = {}, screen = null) {
  const dom = new JSDOM('<!DOCTYPE html><html><head></head><body></body></html>', { url, runScripts: 'outside-only' });
  for (const k of Object.keys(storage)) dom.window.localStorage.setItem(k, storage[k]);
  if (screen) Object.defineProperty(dom.window, 'screen', { configurable: true, get: () => screen });
  dom.window.eval(BOOT);
  const html = dom.window.document.documentElement;
  return { ls: dom.window.localStorage, scale: html.getAttribute('data-scale'), accent: html.getAttribute('data-accent'), size: html.style.getPropertyValue('--ui-size'),
    fit: () => html.style.getPropertyValue('--fit'), win: dom.window };
}

test('boot: --fit is this screen against 1920x1080, the smaller ratio, clamped 0.6-4', () => {
  const cases = [
    [{ width: 1920, height: 1080 }, '1'],
    [{ width: 3840, height: 2160 }, '2'],
    [{ width: 1280, height: 720 }, '0.667'],
    [{ width: 2560, height: 1080 }, '1'],      // ultrawide: the height decides
    [{ width: 1366, height: 768 }, '0.711'],
    [{ width: 400, height: 800 }, '0.6'],      // a phone that picked the TV layout
    [{ width: 15360, height: 8640 }, '4'],
  ];
  for (const [s, want] of cases) assert.strictEqual(boot('http://localhost/', {}, s).fit(), want, s.width + 'x' + s.height);
  assert.strictEqual(boot('http://localhost/', {}, { width: 0, height: 0 }).fit(), '', 'an unknown screen leaves --fit unset (CSS falls back to 1)');
});

test('boot: --fit follows the screen when the window moves', () => {
  const s = { width: 1920, height: 1080 };
  const r = boot('http://localhost/', {}, s);
  s.width = 3840; s.height = 2160;
  r.win.dispatchEvent(new r.win.Event('resize'));
  assert.strictEqual(r.fit(), '2');
});

test('boot: ?size= sets and stores the size step', () => {
  const r = boot('http://localhost/?size=120');
  assert.strictEqual(r.ls.getItem('iso_scale_size'), '120');
  assert.strictEqual(r.size, '1.2');
});

test('boot: a stored size applies with no parameter', () => {
  const r = boot('http://localhost/', { iso_scale_size: '80' });
  assert.strictEqual(r.size, '0.8');
});

test('boot: an out-of-range or odd size is ignored, never applied', () => {
  for (const bad of ['200', '60', '115', 'big', '']) {
    const r = boot('http://localhost/?size=' + bad, { iso_scale_size: '110' });
    assert.strictEqual(r.ls.getItem('iso_scale_size'), '110', bad + ' left the stored size alone');
    assert.strictEqual(r.size, '1.1', bad + ' left the applied size alone');
  }
  const r = boot('http://localhost/', { iso_scale_size: '500' });
  assert.strictEqual(r.size, '', 'a bad stored value is not applied');
});

test('boot: ?size=100 resets', () => {
  const r = boot('http://localhost/?size=100', { iso_scale_size: '130' });
  assert.strictEqual(r.ls.getItem('iso_scale_size'), null);
  assert.strictEqual(r.size, '');
});

test('boot: ?scale=tv pins the layout; ?scale=auto unpins it', () => {
  let r = boot('http://localhost/?scale=tv&size=120');
  assert.strictEqual(r.scale, 'tv');
  assert.strictEqual(r.ls.getItem('iso_scale_manual'), '1');
  assert.strictEqual(r.size, '1.2');
  r = boot('http://localhost/?scale=auto', { iso_scale: 'tv', iso_scale_manual: '1' });
  assert.strictEqual(r.ls.getItem('iso_scale_manual'), null);
  assert.strictEqual(r.scale, 'tv', 'the cached class stays until detection answers');
});

test('boot: ?accent= sets and stores the colour, a stored one applies, mauve resets', () => {
  let r = boot('http://localhost/?accent=peach');
  assert.strictEqual(r.accent, 'peach');
  assert.strictEqual(r.ls.getItem('iso_accent'), 'peach');
  r = boot('http://localhost/', { iso_accent: 'mint' });
  assert.strictEqual(r.accent, 'mint');
  r = boot('http://localhost/?accent=mauve', { iso_accent: 'mint' });
  assert.strictEqual(r.accent, null);
  assert.strictEqual(r.ls.getItem('iso_accent'), null);
  assert.strictEqual(boot('http://localhost/').accent, null, 'nothing picked: the default');
});

test('boot: an accent that is not a plain word is ignored', () => {
  for (const bad of ['', 'Peach', '%22%5D', 'a-b', '7']) {
    const r = boot('http://localhost/?accent=' + bad, { iso_accent: 'teal' });
    assert.strictEqual(r.ls.getItem('iso_accent'), 'teal', bad + ' left the stored colour alone');
    assert.strictEqual(r.accent, 'teal');
  }
  assert.strictEqual(boot('http://localhost/', { iso_accent: '"]' }).accent, null, 'a bad stored value is not applied');
});

// ---- screen.js ----

const CARD = `
  <details class="settings-card" name="settings" open>
    <summary><h3>This screen</h3></summary>
    <div id="this-screen">
      <p data-screen="layout-status"></p>
      <button type="button" data-screen-layout="auto">Auto<span class="this-screen-mark"></span></button>
      <button type="button" data-screen-layout="desktop">Desktop<span class="this-screen-mark"></span></button>
      <button type="button" data-screen-layout="large">Large<span class="this-screen-mark"></span></button>
      <button type="button" data-screen-layout="tv">TV<span class="this-screen-mark"></span></button>
      <button type="button" data-screen-size="-1">Smaller</button>
      <span data-screen="size"></span>
      <button type="button" data-screen-size="1">Bigger</button>
      <button type="button" data-screen-size="0">Reset</button>
      <button type="button" data-screen-accent="mauve">Mauve</button>
      <button type="button" data-screen-accent="peach">Peach</button>
      <button type="button" data-screen-accent="mint"><span class="this-screen-swatch" data-accent="mint"></span>Mint</button>
      <dd data-screen="window"></dd><dd data-screen="screen"></dd>
      <dd data-screen="text"></dd><dd data-screen="detected"></dd>
      LOCAL
    </div>
  </details>`;

function load({ card = true, local = false, storage = {}, scale = { class: '', detects: false }, screens } = {}) {
  const body = card ? CARD.replace('LOCAL', local ? '<ul data-screen="screens"></ul>' : '') : '';
  const html = `<!DOCTYPE html><html${storage.iso_scale ? ` data-scale="${storage.iso_scale}"` : ''}><body>${body}</body></html>`;
  const routes = { '/display/scale': scale };
  if (screens) routes['/display/screens'] = screens;
  const env = loadController('screen.js', { html, storage, stubs: { fetch: makeFetch(routes) } });
  env.root = env.document.documentElement;
  env.q = (s) => env.document.querySelector(s);
  env.click = (s) => env.q(s).click();
  env.ls = env.window.localStorage;
  return env;
}

const pressed = (env) => [...env.document.querySelectorAll('[data-screen-layout]')]
  .filter((b) => b.getAttribute('aria-pressed') === 'true').map((b) => b.dataset.screenLayout);

test('Auto on a server that cannot detect takes the desktop layout and says why', async () => {
  const env = load({ storage: { iso_scale: 'tv' } }); // cached from an old pin, nobody chose it now
  await flush();
  assert.strictEqual(env.root.getAttribute('data-scale'), null, 'the stale TV layout is dropped');
  assert.strictEqual(env.ls.getItem('iso_scale'), null);
  assert.deepStrictEqual(pressed(env), ['auto']);
  assert.match(env.q('[data-screen="layout-status"]').textContent, /only in its own app window/);
  assert.match(env.q('[data-screen="detected"]').textContent, /Not measured/);
});

test('Auto keeps the cached layout on a momentary unknown in app mode', async () => {
  const env = load({ storage: { iso_scale: 'tv' }, scale: { class: '', detects: true } });
  await flush();
  assert.strictEqual(env.root.getAttribute('data-scale'), 'tv');
  assert.strictEqual(env.ls.getItem('iso_scale'), 'tv');
});

test('Auto applies a detected layout and marks it', async () => {
  const env = load({ scale: { class: 'tv', detects: true } });
  await flush();
  assert.strictEqual(env.root.getAttribute('data-scale'), 'tv');
  assert.strictEqual(env.q('[data-screen-layout="tv"] .this-screen-mark').textContent, '(detected)');
  assert.strictEqual(env.q('[data-screen-layout="large"] .this-screen-mark').textContent, '');
});

test('a picked layout applies at once, is remembered, and detection leaves it alone', async () => {
  const env = load({ scale: { class: 'large', detects: true } });
  await flush();
  env.click('[data-screen-layout="tv"]');
  assert.strictEqual(env.root.getAttribute('data-scale'), 'tv');
  assert.strictEqual(env.ls.getItem('iso_scale'), 'tv');
  assert.strictEqual(env.ls.getItem('iso_scale_manual'), '1');
  assert.deepStrictEqual(pressed(env), ['tv']);
  assert.strictEqual(env.q('[data-screen-layout="large"] .this-screen-mark').textContent, '(detected)',
    'the card still marks what Auto would pick');
  const before = env.fetch.calls.filter((c) => c.url.includes('/display/scale')).length;
  env.window.screenX = 3000; // the window moved: detection would re-ask, but the pick holds
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  assert.strictEqual(env.fetch.calls.filter((c) => c.url.includes('/display/scale')).length, before);
  assert.strictEqual(env.root.getAttribute('data-scale'), 'tv');
});

test('choosing Auto again hands the layout back to detection', async () => {
  const env = load({ storage: { iso_scale: 'tv', iso_scale_manual: '1' }, scale: { class: 'large', detects: true } });
  await flush();
  assert.strictEqual(env.root.getAttribute('data-scale'), 'tv');
  env.click('[data-screen-layout="auto"]');
  assert.strictEqual(env.ls.getItem('iso_scale_manual'), null);
  await flush();
  assert.strictEqual(env.root.getAttribute('data-scale'), 'large');
  assert.deepStrictEqual(pressed(env), ['auto']);
});

test('Bigger and Smaller step by 10% between 70% and 150%; Reset goes back to 100%', async () => {
  const env = load();
  await flush();
  const sz = () => env.root.style.getPropertyValue('--ui-size');
  assert.strictEqual(env.q('[data-screen="size"]').textContent, '100%');
  env.click('[data-screen-size="1"]');
  assert.strictEqual(sz(), '1.1');
  assert.strictEqual(env.ls.getItem('iso_scale_size'), '110');
  for (let i = 0; i < 10; i++) env.click('[data-screen-size="1"]');
  assert.strictEqual(sz(), '1.5', 'stops at 150%');
  assert.strictEqual(env.q('[data-screen="size"]').textContent, '150%');
  assert.strictEqual(env.q('[data-screen-size="1"]').getAttribute('aria-disabled'), 'true');
  assert.strictEqual(env.q('[data-screen-size="1"]').disabled, false, 'never disabled: that would drop the remote\'s focus');
  env.q('[data-screen-size="1"]').removeAttribute('aria-disabled'); // past the guard, the step itself holds
  env.click('[data-screen-size="1"]');
  assert.strictEqual(sz(), '1.5', 'the step clamps at 150% on its own');
  env.click('[data-screen-size="0"]');
  assert.strictEqual(sz(), '');
  assert.strictEqual(env.ls.getItem('iso_scale_size'), null);
  for (let i = 0; i < 10; i++) env.click('[data-screen-size="-1"]');
  assert.strictEqual(sz(), '0.7', 'stops at 70%');
  assert.strictEqual(env.q('[data-screen-size="-1"]').getAttribute('aria-disabled'), 'true');
});

test('What Hespera sees: the window and the screen', async () => {
  const env = load();
  await flush();
  assert.strictEqual(env.q('[data-screen="window"]').textContent, env.window.innerWidth + ' × ' + env.window.innerHeight);
  assert.match(env.q('[data-screen="screen"]').textContent, /^\d+ × \d+/);
  assert.match(env.q('[data-screen="text"]').textContent, /Desktop layout at 100%/);
});

test('the screens list is asked for only when the page offers it, and rendered', async () => {
  const lan = load({ screens: { screens: [] } });
  await flush();
  assert.ok(!lan.fetch.calls.some((c) => c.url.includes('/display/screens')), 'a LAN page never asks');

  const env = load({ local: true, screens: { screens: [
    { name: 'HDMI-A-1', inches: 32.1, width: 0, height: 0 },
    { name: 'HDMI-1', inches: 54.6, width: 1920, height: 1080 },
  ] } });
  await flush();
  const items = [...env.document.querySelectorAll('[data-screen="screens"] li')].map((li) => li.textContent);
  assert.deepStrictEqual(items, ['HDMI-A-1: 32.1″', 'HDMI-1: 54.6″, 1920 × 1080']);
});

test('detection runs on pages without the card', async () => {
  const env = load({ card: false, scale: { class: 'tv', detects: true } });
  await flush();
  assert.strictEqual(env.root.getAttribute('data-scale'), 'tv');
  assert.strictEqual(env.ls.getItem('iso_scale'), 'tv');
});

test('a colour applies at once, is remembered and lit; Mauve goes back to the default', async () => {
  const env = load();
  await flush();
  const lit = () => [...env.document.querySelectorAll('[data-screen-accent]')]
    .filter((b) => b.getAttribute('aria-pressed') === 'true').map((b) => b.dataset.screenAccent);
  assert.deepStrictEqual(lit(), ['mauve']);
  env.click('[data-screen-accent="mint"] .this-screen-swatch'); // a press on the dot counts
  assert.strictEqual(env.root.getAttribute('data-accent'), 'mint');
  assert.strictEqual(env.ls.getItem('iso_accent'), 'mint');
  assert.deepStrictEqual(lit(), ['mint']);
  assert.deepStrictEqual(pressed(env), ['auto'], 'the layout is untouched');
  env.click('[data-screen-accent="mauve"]');
  assert.strictEqual(env.root.getAttribute('data-accent'), null);
  assert.strictEqual(env.ls.getItem('iso_accent'), null);
  assert.deepStrictEqual(lit(), ['mauve']);
});
