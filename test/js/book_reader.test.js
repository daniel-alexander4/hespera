'use strict';
// book_reader.js — the CBZ page-stepping + progress-beacon wiring. The EPUB
// iframe mechanics (same-origin scroll restore) are outside jsdom's ceiling
// and stay in live verification.
const test = require('node:test');
const assert = require('node:assert');
const { loadController, makeFetch, flush } = require('./harness');

const readBlob = (env, blob) =>
  new Promise((res) => {
    const r = new env.window.FileReader();
    r.onload = () => res(String(r.result));
    r.readAsText(blob);
  });
const beaconBodies = (env) =>
  Promise.all((env.window.__beacons || []).map((b) => (typeof b.data === 'string' ? b.data : readBlob(env, b.data))));

function fixture({ kind = 'cbz', entries = ['p1.jpg', 'p2.jpg', 'p3.jpg'], startIndex = 0, startFraction = 0, prevBook = 0, nextBook = 0 } = {}) {
  const data = JSON.stringify(entries).replace(/"/g, '&quot;');
  return `
  <main>
    <div id="bookReader" data-book-id="7" data-kind="${kind}" data-entry-count="${entries.length}"
         data-start-index="${startIndex}" data-start-fraction="${startFraction}" data-entries="${data}"${prevBook ? ` data-prev-book="${prevBook}"` : ''}${nextBook ? ` data-next-book="${nextBook}"` : ''}>
      <div class="book-reader-bar">
        <button id="bookPrevBtn"></button><span id="bookPos"></span><button id="bookNextBtn"></button>
      </div>
      <div id="bookStage" tabindex="0"><img id="bookPage" /></div>
    </div>
  </main>`;
}

async function boot(opts = {}) {
  const env = loadController('book_reader.js', {
    html: fixture(opts),
    url: opts.url || 'http://localhost/book/reader?id=7',
    stubs: { fetch: makeFetch({}) },
  });
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  return env;
}

test('boots at the stored page and steps with the buttons', async () => {
  const env = await boot({ startIndex: 1 });
  const page = env.document.getElementById('bookPage');
  assert.ok(page.getAttribute('src').indexOf('/book/asset/7/p2.jpg') >= 0, `resumes at page 2: ${page.getAttribute('src')}`);
  assert.strictEqual(env.document.getElementById('bookPos').textContent, '2 / 3');

  env.document.getElementById('bookNextBtn').dispatchEvent(new env.window.Event('click'));
  assert.ok(page.getAttribute('src').indexOf('p3.jpg') >= 0, 'next steps forward');
  assert.strictEqual(env.document.getElementById('bookNextBtn').getAttribute('aria-disabled'), 'true', 'next dimmed at the last page');

  env.document.getElementById('bookPrevBtn').dispatchEvent(new env.window.Event('click'));
  assert.ok(page.getAttribute('src').indexOf('p2.jpg') >= 0, 'prev steps back');
});

test('a step beacons the position; the last page earns completed', async () => {
  const env = await boot({ startIndex: 1 });
  env.document.getElementById('bookNextBtn').dispatchEvent(new env.window.Event('click'));
  await flush();
  const bodies = (await beaconBodies(env)).map((b) => JSON.parse(b));
  assert.ok(bodies.length >= 1, 'a step flushes a beacon');
  assert.ok(bodies.every((b) => b.book_id === 7), 'beacons carry the book id');
  const last = bodies[bodies.length - 1];
  assert.strictEqual(last.spine_index, 2, 'the landing page is reported');
  assert.strictEqual(last.completed, true, 'reaching the final page reports completed');
  // An earlier beacon (leaving page 2) must NOT claim completion.
  assert.strictEqual(bodies[0].completed, false, 'mid-book beacons never claim completed');
});

test('arrow keys on the focused stage page the comic', async () => {
  const env = await boot({ startIndex: 0 });
  const stage = env.document.getElementById('bookStage');
  const page = env.document.getElementById('bookPage');
  stage.dispatchEvent(new env.window.KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }));
  assert.ok(page.getAttribute('src').indexOf('p2.jpg') >= 0, '→ pages forward');
  stage.dispatchEvent(new env.window.KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true }));
  assert.ok(page.getAttribute('src').indexOf('p1.jpg') >= 0, '← pages back');
  assert.strictEqual(env.document.getElementById('bookPrevBtn').getAttribute('aria-disabled'), 'true', 'prev dimmed at page 1');
});

test('book_reader.js leaves a PDF to pdf_reader.js', async () => {
  const env = loadController('book_reader.js', {
    html: `<main><div id="bookReader" data-book-id="7" data-kind="pdf"><div id="bookStage" tabindex="0"></div></div></main>`,
    url: 'http://localhost/book/reader?id=7',
    stubs: { fetch: makeFetch({}) },
  });
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  assert.strictEqual(env.window.__beacons.length, 0, 'no beacons from book_reader.js for a PDF');
});

// ---- EPUB pages --------------------------------------------------------------
// jsdom has no layout, so each test stands in for the browser: it gives the
// frame's document a width, a scroll width (pages × width, the last page
// partial) and a scrollLeft, then fires the frame's load as a chapter arriving.

function epubFixture({ entries = ['c1.xhtml', 'c2.xhtml', 'c3.xhtml'], startIndex = 0, startFraction = 0 } = {}) {
  const data = JSON.stringify(entries).replace(/"/g, '&quot;');
  return `
  <main>
    <div id="bookReader" data-book-id="7" data-kind="epub" data-entry-count="${entries.length}"
         data-start-index="${startIndex}" data-start-fraction="${startFraction}" data-entries="${data}">
      <div class="book-reader-bar">
        <button id="bookPrevBtn"></button><span id="bookPos"></span><button id="bookNextBtn"></button>
      </div>
      <div id="bookStage" tabindex="0"><iframe id="bookFrame"></iframe></div>
    </div>
  </main>`;
}

async function bootEpub(opts) {
  const env = loadController('book_reader.js', {
    html: epubFixture(opts),
    url: 'http://localhost/book/reader?id=7',
    stubs: { fetch: makeFetch({}) },
  });
  let now = 1000000;
  env.window.Date.now = () => now;
  env.advance = (ms) => { now += ms; };
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  env.frame = env.document.getElementById('bookFrame');
  env.root = env.document.getElementById('bookReader');
  env.stage = env.document.getElementById('bookStage');
  env.pos = () => env.document.getElementById('bookPos').textContent;
  // A chapter arrives: `pages` pages of `width` px; viewport=true makes it a
  // fixed-layout document; noBody makes it an SVG-like document.
  env.load = ({ pages = 5, width = 1000, viewport = false } = {}) => {
    const d = env.frame.contentDocument;
    if (!d.documentElement) d.appendChild(d.createElement('html'));
    d.documentElement.innerHTML = `<head>${viewport ? '<meta name="viewport" content="width=600, height=800">' : ''}</head><body><p>text</p></body>`;
    const se = d.scrollingElement || d.documentElement;
    let left = 0;
    Object.defineProperty(se, 'clientWidth', { configurable: true, get: () => width });
    Object.defineProperty(se, 'scrollWidth', { configurable: true, get: () => width * pages - Math.round(width / 3) });
    Object.defineProperty(se, 'scrollLeft', { configurable: true, get: () => left, set: (v) => { left = v; } });
    env.frame.dispatchEvent(new env.window.Event('load'));
    return { d, se };
  };
  env.key = (target, key) => target.dispatchEvent(new env.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  env.click = (id) => env.document.getElementById(id).dispatchEvent(new env.window.Event('click'));
  env.bodies = async () => (await beaconBodies(env)).map((b) => JSON.parse(b));
  return env;
}

test('EPUB: a chapter is laid out as pages and resumes on the stored page', async () => {
  const env = await bootEpub({ startIndex: 1, startFraction: 0.5 });
  assert.ok(env.frame.getAttribute('src').endsWith('/book/asset/7/c2.xhtml'), 'resumes in chapter 2');
  const { d, se } = env.load({ pages: 5 });
  assert.ok(d.getElementById('hespera-pages'), 'the page style is injected into the chapter');
  assert.match(d.getElementById('hespera-pages').textContent, /column-count/);
  assert.strictEqual(env.root.dataset.pages, '5', 'five pages measured (the last one partial)');
  assert.strictEqual(env.root.dataset.page, '2', 'fraction 0.5 of 5 pages = page 3');
  assert.strictEqual(se.scrollLeft, 2000, 'scrolled to that page edge');
  assert.strictEqual(env.pos(), 'Chapter 2 of 3 · Page 3 of 5');
});

test('EPUB: Next and → turn pages, and the last page crosses into the next chapter', async () => {
  const env = await bootEpub({ startIndex: 0 });
  const { d, se } = env.load({ pages: 3 });
  env.click('bookNextBtn');
  assert.strictEqual(env.root.dataset.page, '1', 'Next turns a page');
  assert.strictEqual(se.scrollLeft, 1000);
  env.key(env.stage, 'ArrowRight');
  assert.strictEqual(env.root.dataset.page, '2', '→ on the stage turns a page');
  env.key(env.stage, 'ArrowLeft');
  assert.strictEqual(env.root.dataset.page, '1', '← turns back');
  env.key(d, 'PageDown');
  assert.strictEqual(env.root.dataset.page, '2', 'PageDown inside the text turns a page');
  assert.ok(env.frame.getAttribute('src').endsWith('c1.xhtml'), 'still in chapter 1 on its last page');
  env.key(env.stage, 'ArrowRight');
  assert.ok(env.frame.getAttribute('src').endsWith('c2.xhtml'), 'past the last page: the next chapter');
  env.load({ pages: 4 });
  assert.strictEqual(env.root.dataset.page, '0', 'a new chapter opens on its first page');
  assert.strictEqual(env.pos(), 'Chapter 2 of 3 · Page 1 of 4');
});

test('EPUB: ↑/↓ on the stage are left to couch (they move the ring, not the page)', async () => {
  const env = await bootEpub({});
  env.load({ pages: 3 });
  const ev = new env.window.KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true });
  env.stage.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, false);
  assert.strictEqual(env.root.dataset.page, '0');
});

test('EPUB: Prev on a chapter\'s first page opens the previous chapter on its LAST page', async () => {
  const env = await bootEpub({ startIndex: 1 });
  env.load({ pages: 3 });
  env.click('bookPrevBtn');
  assert.ok(env.frame.getAttribute('src').endsWith('c1.xhtml'), 'back to chapter 1');
  const { se } = env.load({ pages: 4 });
  assert.strictEqual(env.root.dataset.page, '3', 'its last page');
  assert.strictEqual(se.scrollLeft, 3000);
});

test('EPUB: beacons carry the page as a fraction; only the last chapter\'s last page is completion', async () => {
  const env = await bootEpub({ startIndex: 1 });
  env.load({ pages: 5 });
  env.advance(20000);
  env.click('bookNextBtn'); // page 2 of 5 → fraction 0.25
  await flush();
  let bodies = await env.bodies();
  let last = bodies[bodies.length - 1];
  assert.strictEqual(last.spine_index, 1);
  assert.strictEqual(last.scroll_fraction, 0.25, 'page 1 of 0..4');
  assert.strictEqual(last.completed, false);
  // Into the last chapter, which is ONE page: a fraction test could never
  // pass there (its fraction is 0), the last-page test does.
  for (let i = 0; i < 4; i++) env.click('bookNextBtn');
  assert.ok(env.frame.getAttribute('src').endsWith('c3.xhtml'));
  env.load({ pages: 1 });
  await flush();
  bodies = await env.bodies();
  last = bodies[bodies.length - 1];
  assert.strictEqual(last.spine_index, 2, 'the new chapter is reported once it is laid out');
  assert.strictEqual(last.completed, true, 'the last page of the last chapter completes the book');
  assert.ok(bodies.slice(0, -1).every((b) => b.completed === false), 'nothing earlier claimed completion');
});

test('EPUB: at the very end Next is dimmed, not disabled, so the remote keeps the ring', async () => {
  const env = await bootEpub({ startIndex: 2 });
  env.load({ pages: 2 });
  const next = env.document.getElementById('bookNextBtn');
  next.focus();
  env.click('bookNextBtn');
  assert.strictEqual(next.getAttribute('aria-disabled'), 'true', 'dimmed at the end');
  assert.strictEqual(next.disabled, false, 'never disabled (Chrome blurs a disabled focused button)');
  assert.strictEqual(env.document.activeElement, next);
  env.click('bookNextBtn');
  assert.strictEqual(env.root.dataset.page, '1', 'pressing it at the end does nothing');
});

test('EPUB: a fixed-layout chapter is not paged — it scrolls, and → moves to the next chapter', async () => {
  const env = await bootEpub({});
  const { d } = env.load({ pages: 3, viewport: true });
  assert.strictEqual(d.getElementById('hespera-pages'), null, 'no page style in a fixed-layout document');
  assert.strictEqual(env.pos(), 'Chapter 1 of 3');
  const ev = new env.window.KeyboardEvent('keydown', { key: 'PageDown', bubbles: true, cancelable: true });
  d.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, false, 'inside a scrolling chapter PageDown scrolls natively');
  assert.ok(env.frame.getAttribute('src').endsWith('c1.xhtml'), 'and does not change chapter');
  env.key(env.stage, 'ArrowRight');
  assert.ok(env.frame.getAttribute('src').endsWith('c2.xhtml'));
});

test('EPUB: the wheel turns one page per gesture', async () => {
  const env = await bootEpub({});
  const { d } = env.load({ pages: 5 });
  const wheel = (dy) => d.dispatchEvent(new env.window.WheelEvent('wheel', { deltaY: dy, bubbles: true, cancelable: true }));
  wheel(40); env.advance(30); wheel(40); env.advance(30); wheel(40);
  assert.strictEqual(env.root.dataset.page, '1', 'a stream of wheel events is one turn');
  env.advance(400);
  wheel(-40);
  assert.strictEqual(env.root.dataset.page, '0', 'after a pause, a new gesture turns again');
});

test('EPUB: a scroll the reader didn\'t make (an in-chapter link) snaps to the page holding it', async () => {
  const env = await bootEpub({});
  const { d, se } = env.load({ pages: 5 });
  se.scrollLeft = 2600; // a link jumped to the middle of page 3
  d.dispatchEvent(new env.window.Event('scroll'));
  assert.strictEqual(env.root.dataset.page, '2');
  assert.strictEqual(se.scrollLeft, 2000, 'snapped to the page edge');
});

test('the reader boots once per page, however many load events fire', async () => {
  const env = await boot({ startIndex: 1 }); // ready-state boot + turbo:load
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  env.document.getElementById('bookNextBtn').dispatchEvent(new env.window.Event('click'));
  await flush();
  const bodies = (await beaconBodies(env)).map((b) => JSON.parse(b));
  assert.strictEqual(bodies.length, 2, `one step = one leave + one land beacon, got ${bodies.length}`);
});

test('EPUB: the chapter is padded out to whole pages, so a partly filled last page can be reached', async () => {
  const env = await bootEpub({});
  const { d } = env.load({ pages: 5, width: 1000 }); // content ends a third of a page short
  const end = d.getElementById('hespera-pages-end');
  assert.ok(end, 'an end marker is placed');
  assert.strictEqual(end.style.left, '4999px', 'at the far edge of the last page');
  assert.strictEqual(end.parentNode.lastChild, end, 'after all the content');
});

// The frame element's font size is 16px times the display scale (app.css); the
// book's text, margins and columns follow it.
const pageStyle = (d) => d.getElementById('hespera-pages').textContent;
test('EPUB: the text follows the display scale, on top of the sizes the book sets itself', async () => {
  const env = await bootEpub({});
  env.frame.style.fontSize = '28.8px'; // the TV layout: 1.8
  const real = env.frame.contentWindow.getComputedStyle;
  env.frame.contentWindow.getComputedStyle = (el, ...a) => {
    // This book's root is 10px and its body 15px, until the page style is in.
    if (el.localName === 'html') return { fontSize: '10px' };
    if (el.localName === 'body') return { fontSize: '15px' };
    return real.call(env.frame.contentWindow, el, ...a);
  };
  const { d } = env.load({ pages: 3, width: 1826 });
  assert.match(pageStyle(d), /html \{[^}]*font-size: 18px !important/, 'root 10px x 1.8');
  assert.match(pageStyle(d), /body \{[^}]*font-size: 27px !important/, 'body 15px x 1.8');
  assert.match(pageStyle(d), /padding: 50px 72px !important/, 'the margins grow with it');
  assert.match(pageStyle(d), /column-gap: 144px !important/, 'the gap stays twice the margin, so a page is one frame width');
});

test('EPUB: a 1080p TV page is two columns, and the desktop keeps the book\'s own size', async () => {
  let env = await bootEpub({});
  env.frame.style.fontSize = '28.8px';
  let { d } = env.load({ pages: 3, width: 1826 });
  assert.match(pageStyle(d), /column-count: 2 /, 'not one 60em line, not three');
  env = await bootEpub({});
  env.frame.style.fontSize = '16px';
  ({ d } = env.load({ pages: 3, width: 1158 }));
  assert.match(pageStyle(d), /column-count: 2 /);
  assert.doesNotMatch(pageStyle(d), /font-size/, 'nothing overridden at scale 1');
});

// A comic in a series: paging past either end carries on into the next or
// previous episode — forward onto its first page, back onto its last.
async function bootSeries(opts) {
  const env = await boot(opts);
  env.visits = [];
  env.window.Turbo = { visit: (url) => env.visits.push(url) };
  return env;
}
const click = (env, id) => env.document.getElementById(id).dispatchEvent(new env.window.Event('click'));
const press = (env, key) => env.document.getElementById('bookStage').dispatchEvent(
  new env.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));

test('series: Next on the last page opens the next episode from its first page', async () => {
  const env = await bootSeries({ startIndex: 2, nextBook: 8 });
  assert.strictEqual(env.document.getElementById('bookNextBtn').getAttribute('aria-disabled'), 'false', 'Next stays live with an episode after');
  click(env, 'bookNextBtn');
  assert.deepStrictEqual(env.visits, ['/book/reader?id=8&begin=1']);
  await flush();
  const bodies = (await beaconBodies(env)).map((b) => JSON.parse(b));
  assert.ok(bodies.some((b) => b.book_id === 7 && b.completed === true), 'the finished episode is reported complete before leaving');
  click(env, 'bookNextBtn');
  press(env, 'ArrowRight');
  assert.strictEqual(env.visits.length, 1, 'repeated presses cross once');
});

test('series: → on the last page crosses too, and Prev on page 1 opens the previous episode on its last page', async () => {
  let env = await bootSeries({ startIndex: 2, nextBook: 8 });
  press(env, 'ArrowRight');
  assert.deepStrictEqual(env.visits, ['/book/reader?id=8&begin=1'], 'the remote pages straight on');
  env = await bootSeries({ startIndex: 0, prevBook: 6 });
  assert.strictEqual(env.document.getElementById('bookPrevBtn').getAttribute('aria-disabled'), 'false', 'Prev stays live with an episode before');
  click(env, 'bookPrevBtn');
  assert.deepStrictEqual(env.visits, ['/book/reader?id=6&end=1']);
});

test('series: mid-episode steps stay in the comic, and a lone comic still stops at its ends', async () => {
  let env = await bootSeries({ startIndex: 1, prevBook: 6, nextBook: 8 });
  click(env, 'bookNextBtn');
  click(env, 'bookPrevBtn');
  click(env, 'bookPrevBtn');
  assert.deepStrictEqual(env.visits, [], 'pages inside the episode never leave it');
  env = await bootSeries({ startIndex: 2 });
  click(env, 'bookNextBtn');
  assert.deepStrictEqual(env.visits, [], 'no next episode, no crossing');
  assert.strictEqual(env.document.getElementById('bookNextBtn').getAttribute('aria-disabled'), 'true');
});

// ---- Zoom ------------------------------------------------------------------
// nib's group: Zoom out, the level (press it for 100%), Zoom in, Fit width,
// Fit page. The fit is one setting per device ("page" by default); the CSS
// reads #bookReader's data-fit. A PDF's scale belongs to pdf_reader.js, which
// is told hespera:book-fit / hespera:book-zoom and answers hespera:book-scale.

const ZOOM = `<span><button id="bookZoomOut"></button><button id="bookZoomPct">100%</button><button id="bookZoomIn"></button>
  <button id="bookFitWidth" aria-pressed="false"></button><button id="bookFitPage" class="is-on" aria-pressed="true"></button></span>`;

function zoomComic(storage) {
  const html = fixture().replace('<button id="bookNextBtn"></button>', `<button id="bookNextBtn"></button>${ZOOM}`)
    .replace('data-kind="cbz"', 'data-kind="cbz" data-fit="page"');
  const env = loadController('book_reader.js', { html, url: 'http://localhost/book/reader?id=7', storage, stubs: { fetch: makeFetch({}) } });
  // jsdom lays nothing out: a 1000 px wide page shown 400 px wide at a fit.
  const img = env.document.getElementById('bookPage');
  Object.defineProperty(img, 'naturalWidth', { value: 1000, configurable: true });
  Object.defineProperty(img, 'clientWidth', { get: () => (img.style.width ? parseInt(img.style.width, 10) : 400), configurable: true });
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  return env;
}
function zoomPDF(storage) {
  const html = `<main><div id="bookReader" data-book-id="7" data-kind="pdf" data-fit="page">
    <div class="book-reader-bar">${ZOOM}</div><div id="bookStage" tabindex="0"></div></div></main>`;
  const env = loadController('book_reader.js', { html, url: 'http://localhost/book/reader?id=7', storage, stubs: { fetch: makeFetch({}) } });
  const root = env.document.getElementById('bookReader');
  env.fits = [];
  env.zooms = [];
  root.addEventListener('hespera:book-fit', (e) => env.fits.push(e.detail));
  root.addEventListener('hespera:book-zoom', (e) => env.zooms.push(Math.round(e.detail.scale * 1000) / 1000));
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  return env;
}
const zoomState = (env) => {
  const $ = (id) => env.document.getElementById(id);
  return [$('bookReader').dataset.fit, $('bookFitPage').getAttribute('aria-pressed'), $('bookFitWidth').getAttribute('aria-pressed'), $('bookZoomPct').textContent];
};

test('zoom: a comic fits the page by default and shows its level; Fit width is remembered', async () => {
  const env = zoomComic();
  env.document.getElementById('bookPage').dispatchEvent(new env.window.Event('load'));
  await flush();
  assert.deepStrictEqual(zoomState(env), ['page', 'true', 'false', '40%']);
  click(env, 'bookFitWidth');
  assert.deepStrictEqual(zoomState(env).slice(0, 3), ['width', 'false', 'true']);
  assert.strictEqual(env.window.localStorage.getItem('hespera.bookFit'), 'width', 'the fit is remembered on this device');
  click(env, 'bookFitPage');
  assert.strictEqual(env.window.localStorage.getItem('hespera.bookFit'), 'page');
});

test('zoom: + and − step a comic from where it is, the level returns it to 100%, and the level is not remembered', async () => {
  const env = zoomComic();
  const img = env.document.getElementById('bookPage');
  img.dispatchEvent(new env.window.Event('load'));
  await flush();
  click(env, 'bookZoomIn');
  assert.deepStrictEqual(zoomState(env), ['zoom', 'false', 'false', '46%'], 'one step up from the fit, neither fit marked');
  assert.strictEqual(img.style.width, '460px');
  click(env, 'bookZoomOut');
  click(env, 'bookZoomOut');
  assert.strictEqual(zoomState(env)[3], '35%');
  click(env, 'bookZoomPct');
  assert.strictEqual(img.style.width, '1000px', 'actual size is the image\'s own pixels');
  assert.strictEqual(zoomState(env)[3], '100%');
  img.dispatchEvent(new env.window.Event('load')); // the next page keeps the level
  assert.strictEqual(img.style.width, '1000px');
  assert.strictEqual(env.window.localStorage.getItem('hespera.bookFit'), null, 'a zoom level is not a fit');
  click(env, 'bookFitPage');
  assert.strictEqual(img.style.width, '', 'a fit hands the size back to the CSS');
});

test('zoom: the level stays between 25% and 500%', async () => {
  const env = zoomComic();
  env.document.getElementById('bookPage').dispatchEvent(new env.window.Event('load'));
  await flush();
  for (let i = 0; i < 40; i++) click(env, 'bookZoomIn');
  assert.strictEqual(zoomState(env)[3], '500%');
  for (let i = 0; i < 60; i++) click(env, 'bookZoomOut');
  assert.strictEqual(zoomState(env)[3], '25%');
});

test('zoom: Ctrl +/− and Ctrl+wheel zoom the page instead of the window; a plain wheel is left alone', async () => {
  const env = zoomComic();
  env.document.getElementById('bookPage').dispatchEvent(new env.window.Event('load'));
  await flush();
  const key = (k) => {
    const e = new env.window.KeyboardEvent('keydown', { key: k, ctrlKey: true, bubbles: true, cancelable: true });
    env.window.dispatchEvent(e);
    return e.defaultPrevented;
  };
  assert.strictEqual(key('='), true);
  assert.strictEqual(zoomState(env)[3], '46%');
  assert.strictEqual(key('-'), true);
  assert.strictEqual(zoomState(env)[3], '40%');
  const wheel = (ctrlKey) => {
    const e = new env.window.WheelEvent('wheel', { deltaY: -100, ctrlKey, bubbles: true, cancelable: true });
    env.document.getElementById('bookStage').dispatchEvent(e);
    return e.defaultPrevented;
  };
  assert.strictEqual(wheel(false), false);
  assert.strictEqual(zoomState(env)[3], '40%');
  assert.strictEqual(wheel(true), true);
  assert.strictEqual(zoomState(env)[3], '46%');
  assert.strictEqual(key('0'), true);
  assert.strictEqual(zoomState(env)[0], 'width', 'Ctrl+0 is Fit width, as in nib');
});

test('zoom: a PDF gets the remembered fit, each change is passed to pdf_reader.js, and its scale is shown', async () => {
  let env = zoomPDF({ 'hespera.bookFit': 'width' });
  await flush();
  assert.deepStrictEqual(env.fits, ['width']);
  const root = env.document.getElementById('bookReader');
  root.dispatchEvent(new env.window.CustomEvent('hespera:book-scale', { detail: 1.5 }));
  assert.strictEqual(zoomState(env)[3], '150%');
  click(env, 'bookZoomIn');
  assert.deepStrictEqual(env.zooms, [1.725]);
  assert.strictEqual(root.dataset.fit, 'zoom');
  click(env, 'bookZoomPct');
  assert.deepStrictEqual(env.zooms, [1.725, 1]);
  click(env, 'bookFitPage');
  assert.deepStrictEqual(env.fits, ['width', 'page']);
  env = zoomPDF();
  await flush();
  assert.deepStrictEqual(env.fits, ['page']);
  assert.strictEqual(env.window.__beacons.length, 0, 'book_reader.js sends nothing for a PDF — pdf_reader.js owns its progress');
});

// Make EPUB: while nib works the bar says so; book_reader.js polls /book/epub
// and swaps the line for Open EPUB (or nib's reason) without reloading.
function makeEPUBFixture() {
  return `
  <main>
    <div id="bookReader" data-book-id="7" data-kind="pdf" data-entry-count="0" data-start-index="0" data-start-fraction="0">
      <div class="book-reader-bar">
        <span class="book-epub-status" id="bookEpubStatus" role="status" data-book-epub="7">Making an EPUB…</span>
      </div>
    </div>
  </main>`;
}

async function bootMakeEPUB(answers) {
  let n = 0;
  const fetch = makeFetch({ '/book/epub?id=7': () => answers[Math.min(n++, answers.length - 1)] });
  const env = loadController('book_reader.js', {
    html: makeEPUBFixture(),
    url: 'http://localhost/book/reader?id=7',
    // The poll's 3 s, made a few ms so the test doesn't wait on it.
    stubs: { fetch, setTimeout: (fn) => setTimeout(fn, 2), clearTimeout },
  });
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush(20);
  return { env, fetch };
}

test('Make EPUB: the line becomes Open EPUB when the EPUB is on the shelf', async () => {
  const { env, fetch } = await bootMakeEPUB([{ state: 'making' }, { state: 'done', epub: 12 }]);
  const link = env.document.getElementById('bookEpubLink');
  assert.ok(link, 'Open EPUB link appears');
  assert.strictEqual(link.getAttribute('href'), '/book/reader?id=12');
  assert.strictEqual(env.document.getElementById('bookEpubStatus'), null, 'the status line is replaced');
  const polls = fetch.calls.filter((c) => c.url.indexOf('/book/epub?id=7') >= 0).length;
  await flush(10);
  assert.strictEqual(fetch.calls.filter((c) => c.url.indexOf('/book/epub?id=7') >= 0).length, polls, 'polling stops once done');
});

test("Make EPUB: a refusal shows nib's reason and stops polling", async () => {
  const { env } = await bootMakeEPUB([{ state: 'failed', error: 'every page is a picture with no text (a scan)' }]);
  const st = env.document.getElementById('bookEpubStatus');
  assert.strictEqual(st.textContent, "Couldn't make an EPUB: every page is a picture with no text (a scan)");
  assert.strictEqual(env.document.getElementById('bookEpubLink'), null);
});

test('EPUB: a back key pressed inside the chapter is handed on to the page (couch.js\'s Back)', async () => {
  for (const viewport of [false, true]) {
    const env = await bootEpub();
    const { d } = env.load({ viewport });
    const seen = [];
    env.document.addEventListener('keydown', (e) => seen.push(e.key));
    for (const key of ['Escape', 'Backspace', 'BrowserBack', 'GoBack']) env.key(d.body, key);
    assert.deepStrictEqual(seen, ['Escape', 'Backspace', 'BrowserBack', 'GoBack'], `viewport=${viewport}`);
    seen.length = 0;
    env.key(d.body, 'a');
    assert.deepStrictEqual(seen, [], 'other keys stay in the frame');
  }
});

// --- #135 ---

test('begin=1 and end=1 leave the address with the first save', async () => {
  for (const p of ['begin', 'end']) {
    const env = await boot({ url: `http://localhost/book/reader?id=7&${p}=1`, startIndex: 1 });
    assert.strictEqual(env.window.location.search, `?id=7&${p}=1`, 'kept until something is saved');
    env.document.getElementById('bookNextBtn').dispatchEvent(new env.window.Event('click'));
    assert.strictEqual(env.window.location.search, '?id=7');
  }
});

test('EPUB: leaving before the chapter is laid out saves the stored place, not its first page', async () => {
  const env = await bootEpub({ startIndex: 1, startFraction: 0.5 });
  env.window.dispatchEvent(new env.window.Event('beforeunload'));
  let [b] = await env.bodies();
  assert.deepStrictEqual([b.spine_index, b.scroll_fraction], [1, 0.5]);
  // Laid out and turned: the page on screen again, not the stored fraction.
  env.load({ pages: 5 });
  env.click('bookNextBtn');
  env.window.dispatchEvent(new env.window.Event('beforeunload'));
  b = (await env.bodies()).pop();
  assert.strictEqual(b.scroll_fraction, 0.75, 'page 4 of 5');
  // Into the next chapter and out before it arrives: that chapter's start.
  env.click('bookNextBtn');
  env.click('bookNextBtn');
  env.window.dispatchEvent(new env.window.Event('beforeunload'));
  b = (await env.bodies()).pop();
  assert.deepStrictEqual([b.spine_index, b.scroll_fraction], [2, 0]);
  assert.strictEqual(b.completed, false, 'the last chapter was never seen, so the book is not finished');
  // Back into the previous chapter and out before it arrives: its last page.
  env.load({ pages: 5 });
  env.click('bookPrevBtn');
  env.window.dispatchEvent(new env.window.Event('beforeunload'));
  b = (await env.bodies()).pop();
  assert.deepStrictEqual([b.spine_index, b.scroll_fraction], [1, 1]);
});

test('pagehide saves the page on screen, and says nothing after a beforeunload that did', async () => {
  const env = await bootEpub({ startIndex: 1, startFraction: 0 });
  const fire = (name) => env.window.dispatchEvent(new env.window.Event(name));
  env.load({ pages: 5 });
  env.click('bookNextBtn'); // saves; the next turn is inside the 15 s between saves
  env.click('bookNextBtn');
  const start = (await env.bodies()).length;
  fire('pagehide');
  let sent = (await env.bodies()).slice(start);
  assert.deepStrictEqual(sent.map((b) => b.scroll_fraction), [0.5], 'an iPhone, which fires only pagehide');
  env.click('bookNextBtn');
  const before = (await env.bodies()).length;
  fire('beforeunload');
  fire('pagehide');
  sent = (await env.bodies()).slice(before);
  assert.deepStrictEqual(sent.map((b) => b.scroll_fraction), [0.75], 'one save where both fire');
  env.document.dispatchEvent(new env.window.Event('turbo:before-render'));
  const left = (await env.bodies()).length;
  fire('pagehide');
  assert.strictEqual((await env.bodies()).length, left, 'nothing from a reader already left');
});
