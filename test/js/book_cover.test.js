'use strict';
// book_cover.js — the upload spinner and the PDF cover picker. pdf.js is a
// fake (window.hesperaPdfjsLoader, the same seam as pdf_reader.js) and jsdom
// has no canvas, so the canvas is stubbed to hand back a blob; what is checked
// is what the page does with them: which pages it draws, the buttons it makes,
// what a pick sends, and what it shows after.
const test = require('node:test');
const assert = require('node:assert');
const { loadController, flush } = require('./harness');

function fakePdfjs({ numPages = 8, failIDs = [] } = {}) {
  const log = { opened: [], rendered: [], destroyed: 0, opts: [] };
  const lib = {
    getDocument(o) {
      log.opts.push(o);
      const id = parseInt(String(o.url).split('/').pop(), 10);
      log.opened.push(id);
      const doc = {
        numPages,
        getPage: async (n) => ({
          getViewport: ({ scale }) => ({ width: 600 * scale, height: 800 * scale }),
          render: () => { log.rendered.push(`${id}:${n}`); return { promise: Promise.resolve() }; },
          cleanup() {},
        }),
        // No destroy(): pdf.js 6's document has none — its loading task does.
      };
      return {
        promise: failIDs.includes(id) ? Promise.reject(new Error('bad pdf')) : Promise.resolve(doc),
        destroy() { if (!failIDs.includes(id)) log.destroyed++; },
      };
    },
  };
  return { log, loader: () => Promise.resolve({ lib }) };
}

function stubCanvas(window) {
  window.HTMLCanvasElement.prototype.getContext = () => ({ fillRect() {} });
  window.HTMLCanvasElement.prototype.toBlob = function (cb, type) { cb(new window.Blob(['img'], { type })); };
  let n = 0;
  window.URL.createObjectURL = () => `blob:page-${++n}`;
  window.URL.revokeObjectURL = () => {};
}

function coverPage(ids) {
  return `<main><div id="bookCovers" data-pages="5" data-pdfjs="/x.mjs" data-pdfjs-worker="/w.mjs">
    ${ids.map((id) => `<section data-cover-book="${id}" data-cover-kind="pdf">
      <img data-cover-current hidden /><div data-cover-ph></div>
      <p data-cover-status>Opening</p><div data-cover-pages></div>
      <button data-cover-upload></button><input type="file" data-cover-file hidden /><button data-cover-reset hidden></button>
    </section>`).join('')}
  </div></main>`;
}

async function settle(n = 20) { await flush(n); }

test('cover page: draws the first five pages of each PDF, one book at a time, fetching only what it needs', async () => {
  const fake = fakePdfjs({ numPages: 8 });
  const env = loadController('book_cover.js', { html: coverPage([4, 9]), stubs: { hesperaPdfjsLoader: fake.loader } });
  stubCanvas(env.window);
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await settle();
  assert.deepStrictEqual(fake.log.opened, [4, 9]);
  assert.deepStrictEqual(fake.log.rendered, ['4:1', '4:2', '4:3', '4:4', '4:5', '9:1', '9:2', '9:3', '9:4', '9:5']);
  assert.ok(fake.log.opts.every((o) => o.disableAutoFetch === true && o.disableStream === true), 'ranges only, never the whole file');
  const btns = env.document.querySelectorAll('[data-cover-book="4"] .cover-pick');
  assert.strictEqual(btns.length, 5);
  assert.strictEqual(btns[2].textContent, 'Page 3');
  assert.strictEqual(btns[2].getAttribute('aria-pressed'), 'false');
  assert.strictEqual(env.document.querySelector('[data-cover-book="4"] [data-cover-status]').textContent, 'Pick a page for the cover.');
  assert.strictEqual(fake.log.destroyed, 2, 'each document is closed once its pages are drawn');
  assert.ok(env.document.querySelectorAll('img[src^="blob:"]').length > 0);
  env.document.dispatchEvent(new env.window.Event('turbo:before-cache'));
  assert.strictEqual(env.document.querySelectorAll('img[src^="blob:"]').length, 0, 'no image is left pointing at a revoked URL');
});

test('cover page: a short PDF offers only the pages it has; a broken one says so', async () => {
  const fake = fakePdfjs({ numPages: 2, failIDs: [9] });
  const env = loadController('book_cover.js', { html: coverPage([4, 9]), stubs: { hesperaPdfjsLoader: fake.loader } });
  stubCanvas(env.window);
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await settle();
  assert.strictEqual(env.document.querySelectorAll('[data-cover-book="4"] .cover-pick').length, 2);
  assert.strictEqual(env.document.querySelector('[data-cover-book="9"] [data-cover-status]').textContent, "Couldn't open this PDF.");
});

test('cover page: picking a page posts it as an image and shows it as the cover', async () => {
  const fake = fakePdfjs();
  const calls = [];
  const fetch = async (url, opts) => {
    calls.push({ url, opts });
    return { ok: true, status: 200, json: async () => ({ ok: true, cover: '/art/book/4' }) };
  };
  const env = loadController('book_cover.js', { html: coverPage([4]), stubs: { hesperaPdfjsLoader: fake.loader, fetch } });
  stubCanvas(env.window);
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await settle();
  const btns = env.document.querySelectorAll('.cover-pick');
  btns[2].click();
  await settle();
  assert.strictEqual(calls.length, 1);
  assert.strictEqual(calls[0].url, '/books/cover');
  assert.ok(!env.document.querySelector('[data-cover-reset]').hidden, 'a chosen cover can be removed');
  assert.strictEqual(calls[0].opts.method, 'POST');
  const body = calls[0].opts.body;
  assert.strictEqual(body.get('id'), '4');
  assert.strictEqual(body.get('page'), '3');
  assert.strictEqual(body.get('image').type, 'image/jpeg');
  assert.strictEqual(btns[2].getAttribute('aria-pressed'), 'true');
  assert.strictEqual(btns[0].getAttribute('aria-pressed'), 'false');
  const img = env.document.querySelector('[data-cover-current]');
  assert.ok(!img.hidden && img.src.includes('/art/book/4?v='), 'the new cover shows, past any cached copy');
  assert.ok(env.document.querySelector('[data-cover-ph]').hidden);
  assert.strictEqual(env.document.querySelector('[data-cover-status]').textContent, 'Page 3 is the cover.');
  assert.ok(!btns[0].hasAttribute('aria-disabled'), 'the buttons come back after the save');
});

test('cover page: a refused save says why and leaves nothing marked', async () => {
  const fake = fakePdfjs();
  const fetch = async () => ({ ok: false, status: 503, json: async () => ({ ok: false, error: 'Hespera is busy.' }) });
  const env = loadController('book_cover.js', { html: coverPage([4]), stubs: { hesperaPdfjsLoader: fake.loader, fetch } });
  stubCanvas(env.window);
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await settle();
  const btns = env.document.querySelectorAll('.cover-pick');
  btns[0].click();
  await settle();
  assert.strictEqual(env.document.querySelector('[data-cover-status]').textContent, 'Hespera is busy.');
  assert.ok([...btns].every((b) => b.getAttribute('aria-pressed') === 'false'));
});

function insidePage() {
  return `<main><div id="bookCovers" data-pages="5">
    <section data-cover-book="12" data-cover-kind="inside">
      <img data-cover-current src="/art/book/12" /><div data-cover-ph hidden></div>
      <p data-cover-status>Pick one</p>
      <div data-cover-pages>
        <button class="cover-pick" aria-pressed="false" data-entry="OEBPS/img/cover.jpg"><img /><span>Its cover</span></button>
        <button class="cover-pick" aria-pressed="false" data-entry="OEBPS/img/map one.png"><img /><span>Picture 2</span></button>
      </div>
      <button data-cover-upload></button><input type="file" data-cover-file hidden /><button data-cover-reset></button>
    </section></div></main>`;
}
function recorder(reply) {
  const calls = [];
  const fetch = async (url, opts) => {
    calls.push({ url, opts });
    return { ok: true, status: 200, json: async () => reply(opts.body) };
  };
  return { calls, fetch };
}

test('cover page: a page or picture inside the book is sent by name, and nothing is drawn', async () => {
  const fake = fakePdfjs();
  const { calls, fetch } = recorder(() => ({ ok: true, cover: '/art/book/12' }));
  const env = loadController('book_cover.js', { html: insidePage(), stubs: { hesperaPdfjsLoader: fake.loader, fetch } });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await settle();
  assert.deepStrictEqual(fake.log.opened, [], 'pdf.js is only for PDFs');
  const btns = env.document.querySelectorAll('.cover-pick');
  btns[1].click();
  await settle();
  assert.strictEqual(calls.length, 1);
  assert.strictEqual(calls[0].opts.body.get('id'), '12');
  assert.strictEqual(calls[0].opts.body.get('entry'), 'OEBPS/img/map one.png');
  assert.strictEqual(calls[0].opts.body.get('image'), null);
  assert.strictEqual(btns[1].getAttribute('aria-pressed'), 'true');
  assert.strictEqual(env.document.querySelector('[data-cover-status]').textContent, 'Picture 2 is the cover.');
});

test('cover page: Upload a picture opens the file chooser and sends the file it picks', async () => {
  const { calls, fetch } = recorder(() => ({ ok: true, cover: '/art/book/12' }));
  const env = loadController('book_cover.js', { html: insidePage(), stubs: { fetch } });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await settle();
  const input = env.document.querySelector('[data-cover-file]');
  let opened = 0;
  input.click = () => { opened++; };
  env.document.querySelector('[data-cover-upload]').click();
  assert.strictEqual(opened, 1);
  const file = new env.window.File(['png'], 'mine.png', { type: 'image/png' });
  Object.defineProperty(input, 'files', { value: [file], configurable: true });
  input.dispatchEvent(new env.window.Event('change', { bubbles: true }));
  await settle();
  assert.strictEqual(calls.length, 1);
  assert.strictEqual(calls[0].opts.body.get('image').name, 'mine.png');
  assert.strictEqual(env.document.querySelector('[data-cover-status]').textContent, 'Your picture is the cover.');
  assert.ok([...env.document.querySelectorAll('.cover-pick')].every((b) => b.getAttribute('aria-pressed') === 'false'), 'an upload is none of the pages');
});

test('cover page: Remove the chosen cover resets it and shows the plain cover until the book\'s own is made', async () => {
  const { calls, fetch } = recorder(() => ({ ok: true, cover: '' }));
  const env = loadController('book_cover.js', { html: insidePage(), stubs: { fetch } });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await settle();
  env.document.querySelector('[data-cover-reset]').click();
  await settle();
  assert.strictEqual(calls[0].opts.body.get('reset'), '1');
  assert.ok(env.document.querySelector('[data-cover-current]').hidden);
  assert.ok(!env.document.querySelector('[data-cover-ph]').hidden);
  assert.ok(env.document.querySelector('[data-cover-reset]').hidden, 'nothing left to remove');
});

test('upload: the button spins while the files go up, and a second press sends nothing', async () => {
  const html = `<main><form class="sheet-upload-form" method="post" action="/books/upload">
    <input type="file" name="file" multiple /><button type="submit" id="go">Add books</button></form></main>`;
  const env = loadController('book_cover.js', { html });
  const form = env.document.querySelector('form');
  const btn = env.document.getElementById('go');
  const submit = () => {
    const ev = new env.window.Event('submit', { bubbles: true, cancelable: true });
    form.dispatchEvent(ev);
    return ev.defaultPrevented;
  };
  assert.strictEqual(submit(), false, 'the first press posts');
  assert.ok(btn.querySelector('.free-spinner'), 'spinner shown');
  assert.match(btn.textContent, /Adding/);
  assert.strictEqual(btn.getAttribute('aria-disabled'), 'true');
  assert.strictEqual(btn.disabled, false, 'never disabled: Chrome would drop the ring');
  assert.strictEqual(submit(), true, 'the second press is stopped');
  const back = new env.window.Event('pageshow');
  back.persisted = true;
  env.window.dispatchEvent(back);
  assert.strictEqual(btn.textContent, 'Add books');
  assert.ok(!btn.hasAttribute('aria-disabled'));
  assert.strictEqual(submit(), false, 'usable again after coming back');
});
