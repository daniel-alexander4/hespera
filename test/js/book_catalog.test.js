// Tests for web/static/book_catalog.js — Books → Free books. jsdom drives the
// real controller: an Add submit becomes an in-place fetch whose reply turns the
// button into a "Read" link (keeping the remote's focus), a failure becomes
// Retry with the server's message as text, Add all walks the cards one at a
// time, and the "Getting the catalog…" page polls until the catalog is ready.

const { test } = require('node:test');
const assert = require('node:assert');
const { loadController, makeFetch, flush } = require('./harness');

const card = (id) => `
  <div class="free-card" data-free-card="${id}">
    <div class="band-album-art">
      <img src="https://example.invalid/${id}.jpg" data-free-cover />
      <div class="album-art-ph" hidden>icon</div>
    </div>
    <div class="band-album-meta">
      <form method="post" action="/books/free/add" data-free-add>
        <input type="hidden" name="id" value="${id}" />
        <button type="submit" class="btn free-add">Add</button>
      </form>
      <p class="form-error free-add-error" hidden></p>
    </div>
  </div>`;

function boot({ cards = [1], fetch, extra = '' } = {}) {
  const html = `<!DOCTYPE html><html><body>
    <template data-free-icon="check"><svg class="icon"></svg></template>
    ${extra}
    <div class="band-albums-grid">${cards.map(card).join('')}</div>
  </body></html>`;
  const env = loadController('book_catalog.js', { html, stubs: { fetch } });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  return env;
}

const submit = (env, id) => {
  const form = env.document.querySelector(`[data-free-card="${id}"] form`);
  form.dispatchEvent(new env.window.Event('submit', { bubbles: true, cancelable: true }));
  return form;
};

test('Add posts the form and turns the button into a Read link that keeps focus', async () => {
  const fetch = makeFetch({ '/books/free/add': { ok: true, state: 'added', book_id: 7, href: '/books/view?id=7' } });
  const env = boot({ fetch });
  env.document.querySelector('[data-free-card="1"] button').focus();
  const form = submit(env, 1);
  const busyBtn = form.querySelector('button');
  assert.strictEqual(busyBtn.textContent, 'Adding…', 'shows progress at once');
  // Chrome blurs a focused control when it is disabled (jsdom does not), so
  // busy must be aria-disabled, never the disabled property.
  assert.strictEqual(busyBtn.disabled, false, 'never disabled while busy — that drops focus in Chrome');
  assert.strictEqual(busyBtn.getAttribute('aria-disabled'), 'true');
  await flush();

  const call = fetch.calls.find((c) => c.url.includes('/books/free/add'));
  assert.ok(call, 'posted to the add endpoint');
  assert.strictEqual(call.opts.method, 'POST');
  assert.strictEqual(call.opts.headers.Accept, 'application/json');
  assert.strictEqual(String(call.opts.body), 'id=1');

  const link = env.document.querySelector('[data-free-card="1"] a.free-add');
  assert.ok(link, 'Read link replaced the form');
  assert.strictEqual(link.getAttribute('href'), '/books/view?id=7');
  assert.match(link.textContent, /Read/);
  assert.ok(link.querySelector('svg'), 'carries the check icon');
  assert.strictEqual(env.document.activeElement, link, 'focus moved to the link, not dropped to <body>');
  assert.strictEqual(env.document.querySelector('[data-free-card="1"] .free-add-error'), null);
});

test('a refused add shows Retry and the message as text, and can be retried', async () => {
  let n = 0;
  const fetch = async () => {
    n++;
    if (n === 1) return { ok: false, json: async () => ({ ok: false, message: '<b>Couldn’t</b> add' }) };
    return { ok: true, json: async () => ({ ok: true, href: '/books/view?id=3' }) };
  };
  const env = boot({ fetch });
  const form = submit(env, 1);
  await flush();
  const btn = form.querySelector('button');
  assert.strictEqual(btn.textContent, 'Retry');
  assert.strictEqual(btn.getAttribute('aria-disabled'), null, 'no longer busy');
  const err = env.document.querySelector('.free-add-error');
  assert.strictEqual(err.hidden, false);
  assert.strictEqual(err.textContent, '<b>Couldn’t</b> add', 'message rendered as text, never HTML');
  assert.strictEqual(err.querySelector('b'), null);

  submit(env, 1);
  await flush();
  assert.ok(env.document.querySelector('[data-free-card="1"] a.free-add'), 'retry succeeded');
});

test('a final refusal reads Can’t add, keeps the ring, and never posts again', async () => {
  let n = 0;
  const fetch = async () => {
    n++;
    return { ok: false, json: async () => ({ ok: false, final: true, message: 'This item holds <i>several</i> films.' }) };
  };
  const env = boot({ fetch });
  env.document.querySelector('[data-free-card="1"] button').focus();
  const form = submit(env, 1);
  await flush();
  const btn = form.querySelector('button');
  assert.strictEqual(btn.textContent, 'Can’t add', 'no Retry for what a retry cannot fix');
  assert.strictEqual(btn.getAttribute('aria-disabled'), 'true');
  assert.strictEqual(btn.disabled, false, 'never disabled — that drops the ring in Chrome');
  assert.strictEqual(env.document.activeElement, btn, 'the ring stays on the card');
  const err = env.document.querySelector('.free-add-error');
  assert.strictEqual(err.hidden, false);
  assert.strictEqual(err.textContent, 'This item holds <i>several</i> films.', 'message rendered as text');

  submit(env, 1);
  await flush();
  assert.strictEqual(n, 1, 'a spent form posts nothing');
});

test('a second submit while one is in flight sends nothing', async () => {
  let resolve;
  const calls = [];
  const fetch = (url) => { calls.push(url); return new Promise((r) => { resolve = r; }); };
  const env = boot({ fetch });
  submit(env, 1);
  submit(env, 1);
  assert.strictEqual(calls.length, 1);
  resolve({ ok: true, json: async () => ({ ok: true, href: '/books/view?id=1' }) });
  await flush();
});

test('Add all adds every card one at a time and reports the count', async () => {
  let inFlight = 0, maxInFlight = 0;
  const fetch = async (url, opts) => {
    inFlight++; maxInFlight = Math.max(maxInFlight, inFlight);
    await new Promise((r) => setTimeout(r, 1));
    inFlight--;
    const id = new URLSearchParams(String(opts.body)).get('id');
    if (id === '2') return { ok: false, json: async () => ({ ok: false, message: 'no epub' }) };
    return { ok: true, json: async () => ({ ok: true, href: '/books/view?id=' + id }) };
  };
  const env = boot({ cards: [1, 2, 3], fetch, extra: '<button type="button" data-free-add-all>Add all 3</button>' });
  const btn = env.document.querySelector('[data-free-add-all]');
  btn.click();
  assert.strictEqual(btn.disabled, false, 'never disabled — keeps the ring');
  assert.strictEqual(btn.getAttribute('aria-disabled'), 'true');
  btn.click(); // a second press while running starts nothing
  assert.match(btn.textContent, /^Adding 1 of 3/);
  for (let i = 0; i < 10; i++) { await new Promise((r) => setTimeout(r, 2)); await flush(); }
  assert.strictEqual(maxInFlight, 1, 'one request at a time');
  assert.strictEqual(btn.textContent, 'Added 2 · 1 failed');
  assert.strictEqual(env.document.querySelectorAll('a.free-add').length, 2);
});

test('a missing cover falls back to the book icon', () => {
  const env = boot({ fetch: makeFetch({}) });
  const img = env.document.querySelector('img[data-free-cover]');
  img.dispatchEvent(new env.window.Event('error'));
  assert.strictEqual(img.hidden, true);
  assert.strictEqual(img.nextElementSibling.hidden, false);
});

test('the pending page polls status and reloads once the catalog is ready', async () => {
  let ready = false;
  const fetch = makeFetch({ '/books/free/status': () => ({ ready, pending: !ready, error: '' }) });
  const env = boot({ cards: [], fetch, extra: '<div data-free-pending></div>' });
  const visits = [];
  env.window.Turbo = { visit: (u, o) => visits.push([u, o]) };
  await new Promise((r) => setTimeout(r, 1600));
  await flush();
  assert.strictEqual(visits.length, 0, 'still pending → no reload');
  ready = true;
  await new Promise((r) => setTimeout(r, 2100));
  await flush();
  assert.strictEqual(visits.length, 1);
  assert.strictEqual(visits[0][1].action, 'replace', 'replaces the pending page in history');
  env.document.dispatchEvent(new env.window.Event('turbo:before-cache'));
});

test('a course add writes its progress in place while it runs', async () => {
  let n = 1;
  const fetch = makeFetch({ '/tv/free/course/status': () => ({ pending: true, progress: `Adding lecture ${n} of 3…` }) });
  const env = boot({ cards: [], fetch, extra: '<span data-free-pending="/tv/free/course/status?id=X"><span data-free-progress>Adding lecture 1 of 3…</span></span>' });
  const visits = [];
  env.window.Turbo = { visit: (u, o) => visits.push([u, o]) };
  n = 2;
  await new Promise((r) => setTimeout(r, 1600));
  await flush();
  assert.strictEqual(env.document.querySelector('[data-free-progress]').textContent, 'Adding lecture 2 of 3…');
  assert.strictEqual(visits.length, 0, 'still running → no reload');
  env.document.dispatchEvent(new env.window.Event('turbo:before-cache'));
});

test('the pending poll stops on a never-cached render, and a late reply never reloads the next page', async () => {
  const fetch = makeFetch({ '/books/free/status': () => ({ ready: true, pending: false, error: '' }) });
  let env = boot({ cards: [], fetch, extra: '<div data-free-pending></div>' });
  let visits = [];
  env.window.Turbo = { visit: (u, o) => visits.push([u, o]) };
  env.document.dispatchEvent(new env.window.Event('turbo:before-render'));
  await new Promise((r) => setTimeout(r, 1600));
  await flush();
  assert.strictEqual(fetch.calls.filter((c) => c.url.includes('/books/free/status')).length, 0, 'no poll after the page went');

  // A poll already waiting on its reply when the page goes.
  let release;
  const gate = new Promise((r) => { release = r; });
  const slow = async (url) => { await gate; return { ok: true, json: async () => ({ ready: true, pending: false }) }; };
  env = boot({ cards: [], fetch: slow, extra: '<div data-free-pending></div>' });
  visits = [];
  env.window.Turbo = { visit: (u, o) => visits.push([u, o]) };
  await new Promise((r) => setTimeout(r, 1600)); // the first poll is now in flight
  env.document.querySelector('[data-free-pending]').remove(); // the body swap
  env.document.dispatchEvent(new env.window.Event('turbo:before-render'));
  release();
  await flush();
  assert.strictEqual(visits.length, 0, 'the old page\'s reply must not navigate the new one');
});

test('a page without the pending marker never polls', async () => {
  const fetch = makeFetch({});
  boot({ fetch });
  await new Promise((r) => setTimeout(r, 1600));
  assert.strictEqual(fetch.calls.length, 0);
});
