// Tests for web/static/webcam.js — a webcam page's live picture. jsdom runs
// the real script with its interval captured and the clock moved by hand: the
// picture reloads from its own address (never the page's) once the refresh
// time has passed, with a throwaway parameter so no cache hands back the old
// frame; a failed load shows the note and a good one hides it.

const { test } = require('node:test');
const assert = require('node:assert');
const { loadController } = require('./harness');

const LIVE = 'https://www.nps.gov/webcams-gumo/gumo2.jpg';

function boot(live = LIVE) {
  const html = `<!DOCTYPE html><html><body>
    <figure class="webcam-live-wrap">
      <img src="${live}" data-webcam-live="${live}" data-webcam-refresh="60" alt="" />
      <p data-webcam-missing hidden>The camera didn't send a picture.</p>
      <figcaption><span data-webcam-at></span></figcaption>
    </figure></body></html>`;
  let tickFn = null;
  const env = loadController('webcam.js', { html, stubs: { setInterval: (fn) => { tickFn = fn; return 1; } } });
  let now = 1_000_000;
  env.window.Date.now = () => now;
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  env.advance = (secs) => { now += secs * 1000; tickFn(); };
  env.img = env.document.querySelector('img');
  return env;
}

test('the picture reloads from its own address once the minute is up', () => {
  const env = boot();
  env.advance(30);
  assert.strictEqual(env.img.getAttribute('src'), LIVE, 'reloaded before the refresh time');
  env.advance(31);
  const src = env.img.getAttribute('src');
  assert.ok(src.startsWith(LIVE + '?hespera='), `src = ${src}`);
  const first = src;
  env.advance(61);
  assert.notStrictEqual(env.img.getAttribute('src'), first, 'the second reload reused the first URL');
});

test('an address that has a query keeps it', () => {
  const live = 'https://usgs-nims-images.s3.amazonaws.com/cam/latest.jpg?v=1';
  const env = boot(live);
  env.advance(61);
  assert.ok(env.img.getAttribute('src').startsWith(live + '&hespera='));
});

test('a failed load shows the note, a good one hides it and stamps the time', () => {
  const env = boot();
  const note = env.document.querySelector('[data-webcam-missing]');
  env.img.dispatchEvent(new env.window.Event('error'));
  assert.strictEqual(note.hidden, false);
  env.img.dispatchEvent(new env.window.Event('load'));
  assert.strictEqual(note.hidden, true);
  assert.match(env.document.querySelector('[data-webcam-at]').textContent, /^Last picture /);
});

test('other pages are left alone', () => {
  let tickFn = null;
  const env = loadController('webcam.js', { html: '<!DOCTYPE html><html><body><img src="/x.jpg"></body></html>', stubs: { setInterval: (fn) => { tickFn = fn; return 1; } } });
  env.window.Date.now = () => 9e12;
  tickFn();
  assert.strictEqual(env.document.querySelector('img').getAttribute('src'), '/x.jpg');
});
