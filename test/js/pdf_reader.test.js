'use strict';
// pdf_reader.js — the PDF reader on nib's pdf.js. pdf.js itself is replaced by
// a fake (window.hesperaPdfjsLoader, the reader's test seam) that records what
// the reader drives it with: the page it opens at, fit, editor modes, find
// queries, outline jumps, saves and teardown. Real rendering, the text layer
// and the editors' drawing stay in the live check — jsdom has no canvas.
const test = require('node:test');
const assert = require('node:assert');
const { loadController, flush } = require('./harness');

function fakePdfjs({ numPages = 10, outline = [], failLoad = null, editorThrows = false } = {}) {
  const log = { modes: [], destroyed: 0, saves: 0, finds: [], dests: [] };
  class EventBus {
    constructor() { this.h = {}; }
    on(n, f) { (this.h[n] = this.h[n] || []).push(f); }
    dispatch(n, d) { if (n === 'find') log.finds.push(d); (this.h[n] || []).forEach((f) => f(d)); }
  }
  class PDFLinkService {
    constructor(o) { log.linkOpts = o; }
    setViewer() {}
    setDocument() {}
    goToDestination(d) { log.dests.push(d); }
  }
  class PDFFindController {}
  class GenericL10n {}
  class PDFViewer {
    constructor(o) { log.viewerOpts = o; this.bus = o.eventBus; this._page = 1; this.scrollMode = null; this.currentScaleValue = null; log.viewer = this; }
    setDocument() { setTimeout(() => this.bus.dispatch('pagesinit', {}), 0); }
    get currentPageNumber() { return this._page; }
    // Like pdf.js: a change of page fires pagechanging, the same page nothing.
    set currentPageNumber(n) { if (n === this._page) return; this._page = n; this.bus.dispatch('pagechanging', { pageNumber: n }); }
    set annotationEditorMode(m) { if (editorThrows) throw new Error('editing is disabled'); log.modes.push(m.mode); }
  }
  const doc = {
    numPages,
    annotationStorage: {},
    // pdf.js saves incrementally: the 5 bytes it loaded, then the update.
    getDownloadInfo: async () => ({ length: 5 }),
    saveDocument: async () => { log.saves++; return new Uint8Array([37, 80, 68, 70, 45, 117, 112, 100]); },
    getOutline: async () => outline,
    getPage: async (n) => {
      log.pagesGot = (log.pagesGot || []).concat(n);
      return {
        getViewport: ({ scale }) => ({ width: 600 * scale, height: 800 * scale }),
        render: () => { log.thumbRenders = (log.thumbRenders || []).concat(n); return { promise: Promise.resolve() }; },
        cleanup() {},
      };
    },
    // No destroy(): pdf.js 6's document has none — its loading task does.
  };
  log.doc = doc;
  const lib = {
    AnnotationMode: { ENABLE_FORMS: 2 },
    AnnotationEditorType: { NONE: 0, FREETEXT: 3, HIGHLIGHT: 9, INK: 15 },
    getDocument(o) {
      log.getDocument = o;
      return { promise: failLoad ? Promise.reject(new Error(failLoad)) : Promise.resolve(doc), destroy() { log.destroyed++; } };
    },
  };
  const viewer = {
    EventBus, PDFLinkService, PDFFindController, GenericL10n, PDFViewer,
    ScrollMode: { VERTICAL: 0, PAGE: 3 }, LinkTarget: { BLANK: 2 }, FindState: { FOUND: 0, NOT_FOUND: 1 },
  };
  return { log, loader: () => Promise.resolve({ lib, viewer }) };
}

// A fetch that answers /book/save with the given status and body, in turn.
function saveFetch(replies) {
  const calls = [];
  const fn = async (url, opts) => {
    calls.push({ url: String(url), opts: opts || {} });
    const r = replies.length > 1 ? replies.shift() : replies[0];
    return { ok: r.status < 300, status: r.status, json: async () => r.body };
  };
  fn.calls = calls;
  return fn;
}

function fixture({ startIndex = 0, fit = 'page' } = {}) {
  return `
  <main>
    <div id="bookReader" data-book-id="7" data-kind="pdf" data-start-index="${startIndex}" data-start-fraction="0"
         data-fit="${fit}" data-file-version="V1">
      <div class="book-reader-bar">
        <button id="bookPrevBtn"></button><span id="bookPos"></span><button id="bookNextBtn"></button>
        <button id="pdfThumbsBtn" aria-pressed="true"></button>
        <button id="bookFitPage"></button>
        <button id="pdfFindBtn" aria-expanded="false"></button>
        <button id="pdfOutlineBtn" hidden></button>
        <span class="pdf-tools not-tv">
          <button data-pdf-tool="HIGHLIGHT" aria-pressed="false"></button>
          <button data-pdf-tool="INK" aria-pressed="false"></button>
          <button data-pdf-tool="FREETEXT" aria-pressed="false"></button>
          <button id="pdfSaveBtn" aria-disabled="true"></button>
        </span>
        <form id="bookDelete" data-book-delete method="post" action="/books/delete"><button type="submit">Delete</button></form>
      </div>
      <form id="pdfFind" hidden>
        <input type="search" id="pdfFindQ" /><button type="button" id="pdfFindPrev"></button>
        <button type="submit" id="pdfFindNext"></button><span id="pdfFindCount"></span>
      </form>
      <p id="pdfStatus" hidden><span id="pdfStatusText"></span><button id="pdfSaveAnyway" hidden></button>
        <a id="pdfFallback" href="/book/file/7" hidden></a></p>
      <nav id="pdfThumbs"><ol id="pdfThumbList"><li id="oldThumb"></li></ol></nav>
      <nav id="pdfOutline" data-couch-overlay hidden><button id="pdfOutlineClose" data-couch-dismiss hidden></button><ol id="pdfOutlineList"></ol></nav>
      <div id="bookStage" tabindex="0"><div id="pdfPages"><div class="page" id="inPage"></div></div></div>
    </div>
  </main>`;
}

// An IntersectionObserver the test drives: nothing is "in view" until seen().
function fakeObserver() {
  const made = [];
  class IO {
    constructor(cb, opts) { this.cb = cb; this.opts = opts; this.watched = new Set(); made.push(this); }
    observe(el) { this.watched.add(el); }
    unobserve(el) { this.watched.delete(el); }
    disconnect() { this.watched.clear(); this.disconnected = true; }
    seen(els) { this.cb(els.filter((el) => this.watched.has(el)).map((target) => ({ target, isIntersecting: true }))); }
  }
  IO.made = made;
  return IO;
}

async function boot({ pdf = {}, fetch, startIndex, fit, turbo, storage, resize, url } = {}) {
  const fake = fakePdfjs(pdf);
  const IO = fakeObserver();
  const stubs = {
    hesperaPdfjsLoader: fake.loader, IntersectionObserver: IO,
    fetch: fetch || saveFetch([{ status: 200, body: { ok: true, version: 'V2' } }]),
  };
  if (turbo) stubs.Turbo = turbo;
  if (resize) stubs.ResizeObserver = class { constructor(cb) { resize.fire = cb; } observe() {} disconnect() {} };
  const env = loadController('pdf_reader.js', { html: fixture({ startIndex, fit }), url: url || 'http://localhost/book/reader?id=7', stubs, storage });
  fake.log.IO = IO;
  env.window.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush(4);
  return { env, log: fake.log, $: (id) => env.document.getElementById(id) };
}

const readBlob = (env, blob) => new Promise((res) => {
  const r = new env.window.FileReader();
  r.onload = () => res(JSON.parse(String(r.result)));
  r.readAsText(blob);
});
const beacons = (env) => Promise.all(env.window.__beacons.map((b) => readBlob(env, b.data)));
const key = (env, el, k) => el.dispatchEvent(new env.window.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
const click = (env, el) => el.dispatchEvent(new env.window.Event('click', { bubbles: true }));

test('opens the book file in pdf.js at the stored page, clamped to the book', async () => {
  let { log, $ } = await boot({ startIndex: 4 });
  assert.strictEqual(log.getDocument.url, '/book/file/7');
  assert.strictEqual(log.viewer.currentPageNumber, 5, 'spine_index 4 is page 5');
  assert.strictEqual($('bookPos').textContent, 'Page 5 of 10');
  assert.match(log.viewerOpts.annotationEditorHighlightColors || '', /^yellow=#/,
    'pdf.js needs a highlight palette, or making a highlight throws (getNonHCMColorName on a null map)');
  assert.strictEqual(log.linkOpts.externalLinkTarget, 2, "a web link in the PDF opens in a new tab (couch keeps the TV's remote off it)");
  ({ log, $ } = await boot({ startIndex: 99 }));
  assert.strictEqual(log.viewer.currentPageNumber, 10, 'a stored page past the end opens the last page');
  assert.strictEqual($('bookNextBtn').getAttribute('aria-disabled'), 'true');
});

test('a Turbo snapshot\'s old pages are cleared before the viewer builds its own', async () => {
  const { $ } = await boot();
  assert.strictEqual($('inPage'), null);
});

test('←/→ on the stage and Prev/Next turn pages and report the page; a key inside the page is pdf.js\'s', async () => {
  const { env, log, $ } = await boot();
  key(env, $('bookStage'), 'ArrowRight');
  assert.strictEqual(log.viewer.currentPageNumber, 2);
  const [first] = await beacons(env);
  assert.deepStrictEqual(first, { book_id: 7, spine_index: 1, scroll_fraction: 0, completed: false });
  key(env, $('bookStage'), 'ArrowLeft');
  assert.strictEqual(log.viewer.currentPageNumber, 1);
  click(env, $('bookNextBtn'));
  click(env, $('bookNextBtn'));
  assert.strictEqual(log.viewer.currentPageNumber, 3);
  click(env, $('bookPrevBtn'));
  assert.strictEqual(log.viewer.currentPageNumber, 2);
  // A text box being typed into, a selected mark being nudged: not a page turn.
  const editor = env.document.createElement('div');
  $('pdfPages').appendChild(editor);
  key(env, editor, 'ArrowRight');
  key(env, editor, ' ');
  assert.strictEqual(log.viewer.currentPageNumber, 2);
  // ↑/↓ are couch's (they take the ring up to the toolbar).
  assert.strictEqual(key(env, $('bookStage'), 'ArrowDown'), true, 'not consumed');
});

test('reaching the last page reports the book completed at once', async () => {
  const { env, $ } = await boot({ startIndex: 8 });
  key(env, $('bookStage'), 'PageDown');
  const sent = await beacons(env);
  assert.deepStrictEqual(sent[sent.length - 1], { book_id: 7, spine_index: 9, scroll_fraction: 0, completed: true });
});

test('fit: page fit shows one whole page at a time; the Fit button\'s width fills the width and scrolls', async () => {
  const { env, log, $ } = await boot();
  assert.deepStrictEqual([log.viewer.scrollMode, log.viewer.currentScaleValue], [3, 'page-fit']);
  const root = $('bookReader');
  root.dataset.fit = 'width';
  root.dispatchEvent(new env.window.CustomEvent('hespera:book-fit', { detail: 'width' }));
  assert.deepStrictEqual([log.viewer.scrollMode, log.viewer.currentScaleValue], [0, 'page-width']);
});

test('zoom: a chosen level is set on the viewer and survives a re-fit; a fit button takes over again; every scale change is reported', async () => {
  const resize = {};
  const { env, log, $ } = await boot({ resize });
  const root = $('bookReader');
  const scales = [];
  root.addEventListener('hespera:book-scale', (e) => scales.push(e.detail));
  log.viewer.bus.dispatch('scalechanging', { scale: 0.8 });
  assert.deepStrictEqual(scales, [0.8], 'pdf.js\'s scale goes to the level shown');
  root.dataset.fit = 'zoom';
  root.dispatchEvent(new env.window.CustomEvent('hespera:book-zoom', { detail: { scale: 1.75 } }));
  assert.strictEqual(log.viewer.currentScale, 1.75);
  // A resize re-fits a fit, never a chosen level.
  log.viewer.currentScaleValue = 'untouched';
  resize.fire();
  assert.strictEqual(log.viewer.currentScaleValue, 'untouched');
  root.dataset.fit = 'width';
  root.dispatchEvent(new env.window.CustomEvent('hespera:book-fit', { detail: 'width' }));
  assert.strictEqual(log.viewer.currentScaleValue, 'page-width');
});

test('markup: a tool button switches the pdf.js editor, marking enables Save, Save writes the file', async () => {
  const fetch = saveFetch([{ status: 200, body: { ok: true, version: 'V2' } }]);
  const { env, log, $ } = await boot({ fetch });
  const hl = env.document.querySelector('[data-pdf-tool="HIGHLIGHT"]');
  click(env, hl);
  assert.deepStrictEqual(log.modes, [9]);
  assert.strictEqual(hl.getAttribute('aria-pressed'), 'true');
  click(env, env.document.querySelector('[data-pdf-tool="INK"]'));
  assert.deepStrictEqual(log.modes, [9, 15]);
  assert.strictEqual(hl.getAttribute('aria-pressed'), 'false', 'one tool at a time');
  click(env, env.document.querySelector('[data-pdf-tool="INK"]'));
  assert.deepStrictEqual(log.modes, [9, 15, 0], 'pressing the active tool again puts it down');

  assert.strictEqual($('pdfSaveBtn').getAttribute('aria-disabled'), 'true');
  click(env, $('pdfSaveBtn'));
  await flush();
  assert.strictEqual(fetch.calls.filter((c) => c.url.includes('/book/save')).length, 0, 'nothing to save yet');

  log.doc.annotationStorage.onSetModified();
  assert.strictEqual($('pdfSaveBtn').getAttribute('aria-disabled'), 'false');
  click(env, $('pdfSaveBtn'));
  await flush();
  const saves = fetch.calls.filter((c) => c.url.includes('/book/save'));
  assert.strictEqual(saves.length, 1);
  assert.strictEqual(saves[0].url, '/book/save?id=7&v=V1&base=5');
  assert.strictEqual(saves[0].opts.method, 'POST');
  assert.deepStrictEqual(Array.from(saves[0].opts.body), [117, 112, 100],
    'only the update pdf.js appended travels — the whole PDF cost the tab ~15x its size');
  assert.strictEqual($('pdfSaveBtn').getAttribute('aria-disabled'), 'true', 'saved: nothing left to save');

  log.doc.annotationStorage.onSetModified();
  click(env, $('pdfSaveBtn'));
  await flush();
  assert.strictEqual(fetch.calls.filter((c) => c.url.includes('/book/save'))[1].url, '/book/save?id=7&v=V2&base=5',
    'the next save names the file this one wrote');
});

test('a PDF that forbids markup says so instead of arming a tool', async () => {
  const { env, $ } = await boot({ pdf: { editorThrows: true } });
  const hl = env.document.querySelector('[data-pdf-tool="HIGHLIGHT"]');
  click(env, hl);
  assert.strictEqual(hl.getAttribute('aria-pressed'), 'false');
  assert.strictEqual($('pdfStatus').hidden, false);
  assert.match($('pdfStatusText').textContent, /doesn't allow markup/);
});

test('412: the file changed since it opened — nothing is overwritten until Save anyway', async () => {
  const fetch = saveFetch([
    { status: 412, body: { ok: false, message: 'This file changed after you opened it.' } },
    { status: 200, body: { ok: true, version: 'V3' } },
  ]);
  const { env, log, $ } = await boot({ fetch });
  log.doc.annotationStorage.onSetModified();
  click(env, $('pdfSaveBtn'));
  await flush();
  assert.strictEqual($('pdfStatus').hidden, false);
  assert.strictEqual($('pdfSaveAnyway').hidden, false);
  assert.strictEqual($('pdfSaveBtn').getAttribute('aria-disabled'), 'false', 'still unsaved');
  click(env, $('pdfSaveAnyway'));
  await flush();
  const saves = fetch.calls.filter((c) => c.url.includes('/book/save'));
  assert.strictEqual(saves[0].url, '/book/save?id=7&v=V1&base=5');
  assert.strictEqual(saves[1].url, '/book/save?id=7&v=V1&overwrite=1');
  assert.strictEqual(saves[1].opts.body.length, 8, "Save anyway sends the whole PDF: the file's start is no longer what was loaded");
  assert.strictEqual($('pdfStatus').hidden, true);
});

test('leaving with unsaved markup saves first, then goes; a failed save keeps the page', async () => {
  const visits = [];
  const turbo = { visit: (u) => visits.push(u) };
  let { env, log, $ } = await boot({ turbo });
  log.doc.annotationStorage.onSetModified();
  let ev = new env.window.CustomEvent('turbo:before-visit', { cancelable: true, detail: { url: 'http://localhost/' } });
  env.document.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, true, 'the visit waits for the save');
  await flush();
  assert.deepStrictEqual(visits, ['http://localhost/']);
  assert.strictEqual(env.window.fetch.calls.filter((c) => c.url.includes('/book/save')).length, 1);

  visits.length = 0;
  ({ env, log, $ } = await boot({ turbo, fetch: saveFetch([{ status: 500, body: { ok: false, message: 'disk full' } }]) }));
  log.doc.annotationStorage.onSetModified();
  ev = new env.window.CustomEvent('turbo:before-visit', { cancelable: true, detail: { url: 'http://localhost/' } });
  env.document.dispatchEvent(ev);
  await flush();
  assert.deepStrictEqual(visits, [], 'a failed save does not leave');
  assert.strictEqual($('pdfStatusText').textContent, 'disk full');

  // Nothing unsaved: a visit goes straight through.
  ({ env } = await boot({ turbo }));
  ev = new env.window.CustomEvent('turbo:before-visit', { cancelable: true, detail: { url: 'http://localhost/' } });
  env.document.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, false);
});

test('a confirmed delete drops unsaved markup instead of saving it into the file', async () => {
  const visits = [];
  const { env, log, $ } = await boot({ turbo: { visit: (u) => visits.push(u) } });
  log.doc.annotationStorage.onSetModified();
  const form = $('bookDelete');
  form.addEventListener('submit', (e) => e.preventDefault()); // jsdom would navigate
  form.dispatchEvent(new env.window.Event('submit', { bubbles: true, cancelable: true }));
  const ev = new env.window.CustomEvent('turbo:before-visit', { cancelable: true, detail: { url: 'http://localhost/books' } });
  env.document.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, false, 'the visit is not held for a save');
  const unload = new env.window.Event('beforeunload', { cancelable: true });
  env.window.dispatchEvent(unload);
  assert.strictEqual(unload.defaultPrevented, false, 'no leave-page question');
  await flush();
  assert.strictEqual(env.window.fetch.calls.filter((c) => c.url.includes('/book/save')).length, 0, 'nothing saved');
});

test('closing the window with unsaved markup asks first', async () => {
  const { env, log } = await boot();
  let ev = new env.window.Event('beforeunload', { cancelable: true });
  env.window.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, false);
  log.doc.annotationStorage.onSetModified();
  ev = new env.window.Event('beforeunload', { cancelable: true });
  env.window.dispatchEvent(ev);
  assert.strictEqual(ev.defaultPrevented, true);
});

test('a never-cached render (after a form submit) still tears the reader down', async () => {
  const { env, log } = await boot();
  env.document.dispatchEvent(new env.window.Event('turbo:before-render'));
  await flush();
  assert.strictEqual(log.destroyed, 1);
});

test('teardown saves what is unsaved, then destroys the document', async () => {
  let { env, log } = await boot();
  env.document.dispatchEvent(new env.window.Event('turbo:before-cache'));
  await flush();
  assert.strictEqual(log.destroyed, 1);

  ({ env, log } = await boot());
  log.doc.annotationStorage.onSetModified();
  env.document.dispatchEvent(new env.window.Event('turbo:before-cache'));
  await flush();
  assert.strictEqual(log.saves, 1, 'a visit Turbo could not hold (history Back) still saves');
  assert.strictEqual(env.window.fetch.calls.filter((c) => c.url.includes('/book/save')).length, 1);
  assert.strictEqual(log.destroyed, 1);
});

test('contents: the outline opens as a panel, an entry jumps and closes it; no outline, no button', async () => {
  const outline = [
    { title: 'Chapter 1', dest: 'c1', items: [{ title: '1.1 Limits', dest: [3], items: [] }] },
    { title: 'Publisher site', url: 'https://example.org', dest: null, items: [] },
  ];
  const { env, log, $ } = await boot({ pdf: { outline } });
  assert.strictEqual($('pdfOutlineBtn').hidden, false);
  click(env, $('pdfOutlineBtn'));
  assert.strictEqual($('pdfOutline').hidden, false);
  const items = env.document.querySelectorAll('#pdfOutlineList button.pdf-outline-item');
  assert.deepStrictEqual(Array.from(items).map((b) => b.textContent), ['Chapter 1', '1.1 Limits']);
  assert.strictEqual(env.document.activeElement, items[0], 'the ring lands in the panel');
  click(env, items[1]);
  assert.deepStrictEqual(log.dests, [[3]]);
  assert.strictEqual($('pdfOutline').hidden, true);
  assert.strictEqual(env.document.activeElement, $('bookStage'), 'back on the page');
  // couch's Back dismisses the panel through its [data-couch-dismiss] control.
  click(env, $('pdfOutlineBtn'));
  click(env, $('pdfOutlineClose'));
  assert.strictEqual($('pdfOutline').hidden, true);
  assert.strictEqual(env.document.activeElement, $('pdfOutlineBtn'));

  const none = await boot();
  assert.strictEqual(none.$('pdfOutlineBtn').hidden, true);
});

test('search: a query finds, Enter finds the next, ‹ the previous, and the count shows', async () => {
  const { env, log, $ } = await boot();
  click(env, $('pdfFindBtn'));
  assert.strictEqual($('pdfFind').hidden, false);
  assert.strictEqual(env.document.activeElement, $('pdfFindQ'));
  $('pdfFindQ').value = 'derivative';
  $('pdfFind').dispatchEvent(new env.window.Event('submit', { cancelable: true }));
  $('pdfFind').dispatchEvent(new env.window.Event('submit', { cancelable: true }));
  click(env, $('pdfFindPrev'));
  assert.deepStrictEqual(log.finds.map((f) => [f.query, f.type, f.findPrevious]),
    [['derivative', '', false], ['derivative', 'again', false], ['derivative', 'again', true]]);
  log.viewer.bus.dispatch('updatefindmatchescount', { matchesCount: { current: 2, total: 7 } });
  assert.strictEqual($('pdfFindCount').textContent, '2 of 7');
  log.viewer.bus.dispatch('updatefindcontrolstate', { state: 1, matchesCount: { current: 0, total: 0 } });
  assert.strictEqual($('pdfFindCount').textContent, 'Not found');
});

test('a PDF that will not open says so and offers the file', async () => {
  const { $ } = await boot({ pdf: { failLoad: 'Invalid PDF structure.' } });
  assert.strictEqual($('pdfStatus').hidden, false);
  assert.match($('pdfStatusText').textContent, /couldn't be shown here \(Invalid PDF structure\.\)/);
  assert.strictEqual($('pdfFallback').hidden, false);
});

// jsdom has no canvas: a context that pdf.js's fake render ignores, and a
// toBlob/createObjectURL pair that hands back a recognisable URL.
function fakeCanvas(env) {
  const urls = { made: [], revoked: [] };
  env.window.HTMLCanvasElement.prototype.getContext = () => ({});
  env.window.HTMLCanvasElement.prototype.toBlob = (cb) => cb(new env.window.Blob(['jpg']));
  env.window.URL.createObjectURL = () => { const u = `blob:thumb-${urls.made.length + 1}`; urls.made.push(u); return u; };
  env.window.URL.revokeObjectURL = (u) => urls.revoked.push(u);
  return urls;
}
const thumbButtons = ($) => Array.from($('pdfThumbList').querySelectorAll('.pdf-thumb'));

test('the page sidebar has a thumbnail per page, marks the current one, and a click goes there', async () => {
  const { env, log, $ } = await boot({ startIndex: 2 });
  assert.strictEqual($('oldThumb'), null, "a Turbo snapshot's old thumbnails are cleared");
  const thumbs = thumbButtons($);
  assert.deepStrictEqual(thumbs.map((b) => b.textContent), ['1', '2', '3', '4', '5', '6', '7', '8', '9', '10']);
  assert.strictEqual(thumbs[0].querySelector('img').style.aspectRatio, '600 / 800', "placeholders take page 1's shape");
  const current = () => thumbButtons($).filter((b) => b.classList.contains('is-current')).map((b) => b.dataset.page);
  assert.deepStrictEqual(current(), ['3'], 'the page it opened at is marked');
  assert.strictEqual(thumbs[2].getAttribute('aria-current'), 'page');

  click(env, thumbs[6].querySelector('span'));
  assert.strictEqual(log.viewer.currentPageNumber, 7, 'a click on a thumbnail (or its number) goes to its page');
  assert.deepStrictEqual(current(), ['7'], 'and the mark follows the page, only one at a time');
  assert.strictEqual(thumbs[2].hasAttribute('aria-current'), false);
  key(env, $('bookStage'), 'ArrowRight');
  assert.deepStrictEqual(current(), ['8'], 'turning the page moves the mark too');
});

test('a thumbnail renders only once it scrolls into the sidebar, once, and its image is freed on leave', async () => {
  const { env, log, $ } = await boot();
  const urls = fakeCanvas(env);
  const IO = log.IO.made[0];
  assert.ok(IO, 'thumbnails wait for an IntersectionObserver');
  assert.strictEqual(IO.opts.root, $('pdfThumbs'), "rooted at the sidebar's own scroller");
  assert.strictEqual(log.thumbRenders, undefined, 'nothing renders before it is seen');

  const thumbs = thumbButtons($);
  IO.seen([thumbs[0], thumbs[1]]);
  await flush(8);
  assert.deepStrictEqual(log.thumbRenders, [1, 2]);
  assert.deepStrictEqual(thumbs.slice(0, 3).map((b) => b.querySelector('img').getAttribute('src')), ['blob:thumb-1', 'blob:thumb-2', null]);
  IO.cb([{ target: thumbs[3], isIntersecting: false }]);
  await flush(8);
  assert.deepStrictEqual(log.thumbRenders, [1, 2], 'a thumbnail leaving the view is not rendered');
  IO.seen([thumbs[0], thumbs[4]]);
  await flush(8);
  assert.deepStrictEqual(log.thumbRenders, [1, 2, 5], 'a thumbnail seen again is not rendered again');

  env.document.dispatchEvent(new env.window.Event('turbo:before-cache'));
  assert.deepStrictEqual(urls.revoked, ['blob:thumb-1', 'blob:thumb-2', 'blob:thumb-3']);
  assert.strictEqual(env.document.querySelectorAll('img[src^="blob:"]').length, 0, 'no image is left pointing at a revoked URL');
  assert.strictEqual(IO.disconnected, true);
});

test('Pages shows and hides the sidebar and the choice is remembered on this device', async () => {
  let { env, $ } = await boot();
  assert.strictEqual($('pdfThumbs').hidden, false, 'shown by default');
  click(env, $('pdfThumbsBtn'));
  assert.strictEqual($('pdfThumbs').hidden, true);
  assert.strictEqual($('pdfThumbsBtn').getAttribute('aria-pressed'), 'false');
  assert.strictEqual(env.window.localStorage.getItem('hespera.pdfThumbs'), '0');
  click(env, $('pdfThumbsBtn'));
  assert.strictEqual($('pdfThumbs').hidden, false);
  assert.strictEqual(env.window.localStorage.getItem('hespera.pdfThumbs'), '1');

  ({ $ } = await boot({ storage: { 'hespera.pdfThumbs': '0' } }));
  assert.strictEqual($('pdfThumbs').hidden, true, 'a hidden sidebar stays hidden on the next book');
  assert.strictEqual($('pdfThumbsBtn').getAttribute('aria-pressed'), 'false');
});

test('begin=1 leaves the address with the first save (#135)', async () => {
  const { env, $ } = await boot({ url: 'http://localhost/book/reader?id=7&begin=1' });
  assert.strictEqual(env.window.location.search, '?id=7&begin=1');
  key(env, $('bookStage'), 'ArrowRight');
  assert.strictEqual(env.window.location.search, '?id=7');
});

test('pagehide saves the page on screen, and says nothing after a beforeunload that did', async () => {
  const { env } = await boot();
  const fire = (name) => env.window.dispatchEvent(new env.window.Event(name, { cancelable: true }));
  const pages = async () => (await beacons(env)).map((b) => b.spine_index);
  const step = () => env.document.getElementById('bookNextBtn').dispatchEvent(new env.window.Event('click'));
  step(); // the first turn saves; the next is inside the 15 s between saves
  step();
  const from = await pages();
  fire('pagehide');
  const hidden = await pages();
  assert.strictEqual(hidden.length, from.length + 1, 'an iPhone, which fires only pagehide');
  assert.strictEqual(hidden.pop(), from.pop() + 1);
  step();
  const before = (await pages()).length;
  fire('beforeunload');
  fire('pagehide');
  assert.strictEqual((await pages()).length, before + 1, 'one save where both fire');
  env.document.dispatchEvent(new env.window.Event('turbo:before-render'));
  const left = (await pages()).length;
  fire('pagehide');
  assert.strictEqual((await pages()).length, left, 'nothing from a reader already left');
});
