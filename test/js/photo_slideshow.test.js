// Tests for web/static/photo_slideshow.js — the Photos / Museum art slideshow.
// jsdom drives the real controller through its DOM: the timer is faked so a
// test can fire "the interval elapsed" by hand, and the screen wake lock is a
// recording stub.

const { test } = require('node:test');
const assert = require('node:assert');
const { loadController, flush } = require('./harness');

const SLIDES = [
  { id: 11, name: 'IMG_1', when: 'July 4, 2019' },
  { id: 12, name: 'Repose', credit: 'John White Alexander. Repose, 1895. The Metropolitan Museum of Art.' },
  { id: 13, name: 'IMG_3' },
];

function boot({ start = 0, picked = false, slides = SLIDES, storage = {}, usingMouse = false, random = null } = {}) {
  let nextId = 1;
  const timers = new Map();
  const lockLog = [];
  const env = loadController('photo_slideshow.js', {
    html: `<!DOCTYPE html><html${usingMouse ? ' class="using-mouse"' : ''}><body>
      <div class="slideshow" id="slideshow" data-start="${start}"${picked ? ' data-picked' : ''} data-count="${slides.length}">
        <div class="slideshow-stage" id="slideshowStage" tabindex="-1">
          <img class="slideshow-img" alt=""><img class="slideshow-img" alt="">
          <div class="slideshow-caption"><div class="slideshow-name"></div><div class="slideshow-credit"></div></div>
          <div class="slideshow-paused" hidden></div>
        </div>
        <div class="slideshow-bar" id="slideshowBar">
          <a href="/photos" data-couch-parent>Exit</a>
          <button type="button" data-slide="prev"></button>
          <button type="button" data-slide="toggle" aria-label="Pause"></button>
          <button type="button" data-slide="next"></button>
          <span class="slideshow-pos"></span>
          <form class="slideshow-options">
            <select name="interval">${['3', '5', '8', '10', '15', '30', '60', '300'].map((v) => `<option value="${v}">${v}</option>`).join('')}</select>
            <select name="order"><option value="list">l</option><option value="shuffle">s</option></select>
            <select name="effect"><option value="fade">f</option><option value="zoom">z</option><option value="none">n</option></select>
            <select name="fit"><option value="contain">c</option><option value="cover">v</option></select>
            <select name="captions"><option value="on">on</option><option value="off">off</option></select>
            <select name="repeat"><option value="on">on</option><option value="off">off</option></select>
          </form>
        </div>
        <script type="application/json" id="slideshowData">${JSON.stringify(slides)}</script>
      </div>
    </body></html>`,
    url: 'http://localhost/photos/slideshow',
    storage,
    stubs: {
      setTimeout: (fn, ms) => { const id = nextId++; timers.set(id, { fn, ms }); return id; },
      clearTimeout: (id) => { timers.delete(id); },
    },
  });
  env.window.navigator.wakeLock = {
    request: (kind) => {
      const l = new env.window.EventTarget();
      l.release = () => { lockLog.push('release'); return Promise.resolve(); };
      lockLog.push('request:' + kind);
      return Promise.resolve(l);
    },
  };
  env.timers = timers;
  env.lockLog = lockLog;
  // The slide timer is the one pending timer that isn't the 3 s idle timer.
  env.slideTimer = () => [...timers.entries()].find(([, t]) => t.ms !== 3000);
  env.elapse = () => {
    const t = env.slideTimer();
    assert.ok(t, 'a slide timer is pending');
    timers.delete(t[0]);
    t[1].fn();
  };
  if (random) env.window.Math.random = random;
  env.idle = () => {
    const t = [...timers.entries()].find(([, x]) => x.ms === 3000);
    assert.ok(t, 'an idle timer is pending');
    timers.delete(t[0]);
    t[1].fn();
  };
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  const $ = (s) => env.document.querySelector(s);
  env.$ = $;
  env.shown = () => $('.slideshow-img.is-on').getAttribute('src');
  env.pos = () => $('.slideshow-pos').textContent;
  env.press = (key) => {
    const e = new env.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
    $('#slideshowStage').dispatchEvent(e);
    return e;
  };
  env.choose = (name, value) => {
    const s = $(`select[name="${name}"]`);
    s.value = value;
    s.dispatchEvent(new env.window.Event('change', { bubbles: true }));
  };
  return env;
}

test('starts on the chosen picture with its caption, and takes the focus', () => {
  const env = boot({ start: 1 });
  assert.strictEqual(env.shown(), '/photos/full/12');
  assert.strictEqual(env.$('.slideshow-name').textContent, 'Repose');
  assert.match(env.$('.slideshow-credit').textContent, /Metropolitan Museum/);
  assert.strictEqual(env.pos(), '2 / 3');
  assert.strictEqual(env.document.activeElement.id, 'slideshowStage');
  assert.strictEqual(env.slideTimer()[1].ms, 8000, 'default is 8 seconds a picture');
  env.elapse();
  assert.strictEqual(env.shown(), '/photos/full/13');
  assert.strictEqual(env.$('.slideshow-credit').textContent, '', 'no credit, no date: nothing');
  env.elapse();
  assert.strictEqual(env.shown(), '/photos/full/11', 'starts over at the end by default');
  assert.strictEqual(env.$('.slideshow-credit').textContent, 'July 4, 2019', 'a photo shows its date');
});

test('a mouse visit is not focus-stolen', () => {
  const env = boot({ usingMouse: true });
  assert.notStrictEqual(env.document.activeElement.id, 'slideshowStage');
});

test('arrows step and are consumed before couch; Enter pauses and resumes', () => {
  const env = boot();
  let e = env.press('ArrowRight');
  assert.strictEqual(e.defaultPrevented, true);
  assert.strictEqual(env.shown(), '/photos/full/12');
  env.press('ArrowLeft');
  env.press('ArrowLeft');
  assert.strictEqual(env.shown(), '/photos/full/13', 'Left from the first wraps to the last');
  assert.strictEqual(env.press('ArrowDown').defaultPrevented, true);
  assert.strictEqual(env.document.activeElement.dataset.slide, 'toggle', 'Down puts the ring on Play/Pause');
  const up = (el, engaged) => {
    el.focus();
    if (engaged) el.setAttribute('data-couch-engaged', '');
    const ev = new env.window.KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true });
    el.dispatchEvent(ev);
    return ev;
  };
  const sel = env.$('select[name="interval"]');
  assert.strictEqual(up(sel, true).defaultPrevented, false, 'an engaged select keeps its arrows');
  assert.strictEqual(env.document.activeElement, sel);
  sel.removeAttribute('data-couch-engaged');
  assert.strictEqual(up(sel, false).defaultPrevented, true);
  assert.strictEqual(env.document.activeElement.id, 'slideshowStage', 'Up from the bar returns to the picture');

  e = env.press('Enter');
  assert.strictEqual(e.defaultPrevented, true);
  assert.ok(env.$('#slideshow').classList.contains('is-paused'));
  assert.strictEqual(env.$('.slideshow-paused').hidden, false);
  assert.strictEqual(env.slideTimer(), undefined, 'paused: nothing advances');
  env.press(' ');
  assert.ok(!env.$('#slideshow').classList.contains('is-paused'));
  assert.ok(env.slideTimer(), 'playing again');
});

test('at the TV scale the options wrap: Up from them is couch\'s, not a jump to the picture', () => {
  const env = boot();
  const rect = (top, bottom) => () => ({ top, bottom, left: 0, right: 10, width: 10, height: bottom - top });
  for (const el of env.document.querySelectorAll('#slideshowBar a, #slideshowBar button')) el.getBoundingClientRect = rect(700, 740);
  for (const el of env.document.querySelectorAll('#slideshowBar select')) el.getBoundingClientRect = rect(750, 790);
  const sel = env.$('select[name="order"]');
  sel.focus();
  const ev = new env.window.KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true });
  sel.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, false, 'left to couch, which moves to the transport row');
  const btn = env.$('[data-slide="next"]');
  btn.focus();
  const ev2 = new env.window.KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true });
  btn.dispatchEvent(ev2);
  assert.strictEqual(ev2.defaultPrevented, true);
  assert.strictEqual(env.document.activeElement.id, 'slideshowStage', 'the top row climbs to the picture');
});

test('a key pressed elsewhere (in the bar) is not the stage\'s', () => {
  const env = boot();
  const btn = env.$('[data-slide="next"]');
  const e = new env.window.KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true });
  btn.dispatchEvent(e);
  assert.strictEqual(e.defaultPrevented, false);
  assert.strictEqual(env.shown(), '/photos/full/11');
  btn.click();
  assert.strictEqual(env.shown(), '/photos/full/12', 'the Next button steps');
});

test('options are kept per device and read back; a bad stored value is ignored', () => {
  const env = boot({ storage: { 'hespera.slideshow': JSON.stringify({ interval: '30', fit: 'cover', effect: 'bogus' }) } });
  const root = env.$('#slideshow');
  assert.strictEqual(env.slideTimer()[1].ms, 30000);
  assert.strictEqual(root.dataset.fit, 'cover');
  assert.strictEqual(root.dataset.effect, 'fade', 'unknown effect falls back to fade');
  assert.strictEqual(env.$('select[name="interval"]').value, '30', 'the form shows the stored choice');

  env.choose('interval', '5');
  assert.strictEqual(env.slideTimer()[1].ms, 5000, 'a new interval takes effect at once');
  env.choose('captions', 'off');
  assert.strictEqual(root.dataset.captions, 'off');
  const saved = JSON.parse(env.window.localStorage.getItem('hespera.slideshow'));
  assert.deepStrictEqual(saved, { interval: '5', order: 'list', effect: 'fade', fit: 'cover', captions: 'off', repeat: 'on' });
});

test('"At the end: Stop" stops on the last picture; a press still wraps', () => {
  const env = boot({ start: 2, storage: { 'hespera.slideshow': JSON.stringify({ repeat: 'off' }) } });
  env.elapse();
  assert.strictEqual(env.shown(), '/photos/full/13', 'stays on the last picture');
  assert.ok(env.$('#slideshow').classList.contains('is-paused'));
  assert.strictEqual(env.slideTimer(), undefined);
  env.press('Enter');
  assert.strictEqual(env.shown(), '/photos/full/11', 'Play after the end starts over');
});

test('shuffle keeps the starting picture first and shows each once a round', () => {
  const slides = Array.from({ length: 12 }, (_, i) => ({ id: 100 + i, name: 'p' + i }));
  const env = boot({ start: 5, picked: true, slides, storage: { 'hespera.slideshow': JSON.stringify({ order: 'shuffle' }) } });
  // The counter is the picture's own number, so the jumps show: the 6th
  // picture is first, and reads 6, not 1.
  assert.strictEqual(env.pos(), '6 / 12 · shuffled');
  const seen = [env.shown()];
  for (let i = 1; i < slides.length; i++) { env.elapse(); seen.push(env.shown()); }
  assert.strictEqual(seen[0], '/photos/full/105');
  env.choose('order', 'list');
  assert.match(env.pos(), /^\d+ \/ 12$/, 'In order: no shuffled mark, at once');
  assert.strictEqual(new Set(seen).size, slides.length, 'every picture once, none twice');
});

test('holds a screen wake lock while playing and lets it go on pause and on leaving', async () => {
  const env = boot();
  await flush();
  assert.deepStrictEqual(env.lockLog, ['request:screen']);
  env.press('Enter');
  await flush();
  assert.deepStrictEqual(env.lockLog, ['request:screen', 'release']);
  env.press('Enter');
  await flush();
  env.document.dispatchEvent(new env.window.Event('turbo:before-cache'));
  await flush();
  assert.deepStrictEqual(env.lockLog, ['request:screen', 'release', 'request:screen', 'release']);
  assert.strictEqual(env.slideTimer(), undefined, 'no timer outlives the page');
  env.press('ArrowRight');
  assert.strictEqual(env.shown(), '/photos/full/11', 'listeners are gone');
});

test('a shuffle not begun from a picture starts anywhere, not on the first every time', () => {
  const slides = Array.from({ length: 10 }, (_, i) => ({ id: 200 + i, name: 'p' + i }));
  const shuffle = { 'hespera.slideshow': JSON.stringify({ order: 'shuffle' }) };
  // Math.random 0.75 → the first pick is slide 7; the shuffle after it keeps it first.
  let env = boot({ slides, storage: shuffle, random: () => 0.75 });
  assert.strictEqual(env.shown(), '/photos/full/207');
  // Begun from a picture: there, whatever the dice say.
  env = boot({ start: 2, picked: true, slides, storage: shuffle, random: () => 0.75 });
  assert.strictEqual(env.shown(), '/photos/full/202');
  // In order: the list's start.
  env = boot({ slides, random: () => 0.75 });
  assert.strictEqual(env.shown(), '/photos/full/200');
});

test('the bar hides after 3 s wherever the ring is, playing or paused; the stage takes the ring', () => {
  const env = boot();
  const root = env.$('#slideshow');
  const toggle = env.$('[data-slide="toggle"]');
  env.press('ArrowDown');
  assert.strictEqual(env.document.activeElement, toggle);
  env.idle();
  assert.ok(root.classList.contains('is-idle'), 'hidden with the ring in the bar');
  assert.strictEqual(env.document.activeElement, env.$('#slideshowStage'), 'the ring left the hidden bar');
  env.press('Enter'); // pause — a key wakes the bar
  assert.ok(!root.classList.contains('is-idle'));
  assert.ok(root.classList.contains('is-paused'));
  env.idle();
  assert.ok(root.classList.contains('is-idle'), 'hidden while paused too');
});

test('the bar waits while a control is engaged, the pointer is on it, or a popup is open', () => {
  const env = boot();
  const root = env.$('#slideshow');
  const bar = env.$('#slideshowBar');
  const sel = env.$('select[name="effect"]');
  sel.focus();
  sel.setAttribute('data-couch-engaged', '');
  env.idle();
  assert.ok(!root.classList.contains('is-idle'), 'engaged: stays');
  assert.strictEqual(env.document.activeElement, sel, 'an engaged select keeps the ring');
  sel.removeAttribute('data-couch-engaged');
  env.idle();
  assert.ok(root.classList.contains('is-idle'), 'released: hides');

  bar.dispatchEvent(new env.window.MouseEvent('mouseenter'));
  env.idle();
  assert.ok(!root.classList.contains('is-idle'), 'pointer on the bar: stays');
  bar.dispatchEvent(new env.window.MouseEvent('mouseleave'));
  env.idle();
  assert.ok(root.classList.contains('is-idle'), 'pointer gone: hides');

  sel.dispatchEvent(new env.window.MouseEvent('mousedown', { bubbles: true }));
  env.idle();
  assert.ok(!root.classList.contains('is-idle'), 'popup open: stays');
  env.choose('effect', 'zoom');
  env.idle();
  assert.ok(root.classList.contains('is-idle'), 'picked from: hides');
});

test('pan and zoom: each picture gets its own move and keeps moving while it fades out', () => {
  const rolls = [0.1, 0.9, 0.2, 0.5, 0.5, 0.95, 0.7, 0.3, 0.4];
  let n = 0;
  const env = boot({ storage: { 'hespera.slideshow': JSON.stringify({ effect: 'zoom' }) }, random: () => rolls[n++ % rolls.length] });
  // The first picture goes into the second <img>; they alternate from there.
  const [b, a] = env.document.querySelectorAll('.slideshow-img');
  assert.ok(a.classList.contains('is-moving'));
  const firstMove = a.style.getPropertyValue('--kb-from') + ' → ' + a.style.getPropertyValue('--kb-to');
  assert.match(firstMove, /scale\(1\.25\)/);
  env.elapse();
  assert.ok(!a.classList.contains('is-on') && a.classList.contains('is-moving'), 'the outgoing picture keeps its move through the fade');
  assert.ok(b.classList.contains('is-on') && b.classList.contains('is-moving'));
  const secondMove = b.style.getPropertyValue('--kb-from') + ' → ' + b.style.getPropertyValue('--kb-to');
  assert.notStrictEqual(secondMove, firstMove, 'a different move');
  env.elapse();
  assert.ok(a.classList.contains('is-on') && a.classList.contains('is-moving'), 'reused and restarted');
});
