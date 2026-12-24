// Page-leave teardowns. Turbo fires turbo:before-cache only when it caches the
// outgoing page, and it skips that after a non-GET form submit (vendored Turbo
// 8.0.12: formSubmissionSucceededWithResponse → shouldCacheSnapshot =
// formSubmission.isSafe). turbo:before-render fires on every render, so a
// poll or document listener that stops only on before-cache leaks past every
// settings save, Approve or Skip. These drive the real scripts — job_status.js
// and the page-local <script>s lifted out of their templates — and leave with
// before-render alone.

const { test, after } = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { loadController, makeFetch, flush } = require('./harness');

const TEMPLATES = path.join(__dirname, '..', '..', 'web', 'templates');

// Fake timers: the scripts' setTimeout/clearTimeout land here, so a test can
// see what is still scheduled and run it on demand.
function fakeTimers() {
  const due = new Map();
  let next = 1;
  return {
    setTimeout: (fn, ms) => { const id = next++; due.set(id, { fn, ms }); return id; },
    clearTimeout: (id) => { due.delete(id); },
    setInterval: (fn, ms) => { const id = next++; due.set(id, { fn, ms }); return id; },
    clearInterval: (id) => { due.delete(id); },
    pending: () => due.size,
    runAll: () => { const fns = [...due.values()].map((d) => d.fn); due.clear(); fns.forEach((fn) => fn()); },
  };
}

// The page-local <script> in a template that contains marker, written to a temp
// dir so the harness can load it like a static controller. Every dir made here
// is removed when the file's tests finish.
const tempDirs = [];
after(() => { tempDirs.forEach((d) => fs.rmSync(d, { recursive: true, force: true })); });

function templateScript(file, marker) {
  const src = fs.readFileSync(path.join(TEMPLATES, file), 'utf8');
  const scripts = [...src.matchAll(/<script>([\s\S]*?)<\/script>/g)].map((m) => m[1]);
  const body = scripts.find((s) => s.indexOf(marker) >= 0);
  assert.ok(body, `no <script> in ${file} contains ${marker}`);
  assert.ok(body.indexOf('{{') < 0, 'the script carries no template actions');
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'hespera-leave-'));
  tempDirs.push(dir);
  fs.writeFileSync(path.join(dir, 'page.js'), body);
  return dir;
}

const render = (env) => env.document.dispatchEvent(new env.window.Event('turbo:before-render'));
const count = (env, needle) => env.fetch.calls.filter((c) => c.url.indexOf(needle) >= 0).length;

// --- job_status.js ---

const jobStatusHTML = `<!DOCTYPE html><html><body>
  <span data-lib-status="1"></span>
  <form data-live-job action="/libraries/scan" method="post"><input name="id" value="1"></form>
</body></html>`;
const running = { jobs: { 1: { status: 'running', type: 'scan', current: 1, total: 2 } } };

test('job_status: the live poll stops on a render that was never cached', async () => {
  const t = fakeTimers();
  const env = loadController('job_status.js', {
    html: jobStatusHTML,
    stubs: { fetch: makeFetch({ '/libraries/jobs-status': running }), setTimeout: t.setTimeout, clearTimeout: t.clearTimeout },
  });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  assert.strictEqual(count(env, '/libraries/jobs-status'), 1, 'polled on load');
  assert.ok(t.pending() > 0, 'a running job keeps the poll scheduled');
  render(env);
  t.runAll();
  await flush();
  assert.strictEqual(count(env, '/libraries/jobs-status'), 1, 'no poll after the page went');
});

test('job_status: a poll in flight when the page goes does not reschedule', async () => {
  const t = fakeTimers();
  let release;
  const gate = new Promise((r) => { release = r; });
  const calls = [];
  const fetch = async (url) => {
    calls.push({ url: String(url) });
    await gate;
    return { ok: true, json: async () => running };
  };
  fetch.calls = calls;
  const env = loadController('job_status.js', {
    html: jobStatusHTML,
    stubs: { fetch, setTimeout: t.setTimeout, clearTimeout: t.clearTimeout },
  });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  render(env);
  release();
  await flush();
  assert.strictEqual(t.pending(), 0, 'the late reply schedules nothing');
  assert.strictEqual(env.document.querySelector('[data-lib-status="1"]').textContent, '', 'and paints no badge');
});

test('job_status: a Scan click answered after the page went starts no poll', async () => {
  const t = fakeTimers();
  let release;
  const gate = new Promise((r) => { release = r; });
  const calls = [];
  const fetch = async (url) => {
    calls.push({ url: String(url) });
    if (String(url).indexOf('/libraries/scan') >= 0) await gate;
    return { ok: true, json: async () => ({ jobs: {} }) };
  };
  fetch.calls = calls;
  const env = loadController('job_status.js', {
    html: jobStatusHTML,
    stubs: { fetch, setTimeout: t.setTimeout, clearTimeout: t.clearTimeout },
  });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  await flush();
  const form = env.document.querySelector('form[data-live-job]');
  form.dispatchEvent(new env.window.Event('submit', { cancelable: true, bubbles: true }));
  render(env);
  release();
  await flush();
  assert.strictEqual(t.pending(), 0, 'the late answer to the click schedules no poll');
});

// --- settings.html: the Job Status card's jobs poll ---

test('settings: the jobs poll stops on a render that was never cached (a settings save)', async () => {
  const t = fakeTimers();
  const dir = templateScript('settings.html', "'/settings/jobs/fragment'");
  const env = loadController('page.js', {
    dir,
    html: '<!DOCTYPE html><html><body><div id="jobs-container"><span class="badge-running"></span></div></body></html>',
    stubs: { fetch: makeFetch({ '/settings/jobs/fragment': {} }), setTimeout: t.setTimeout, clearTimeout: t.clearTimeout },
  });
  assert.ok(t.pending() > 0, 'the poll is scheduled');
  t.runAll();
  await flush();
  assert.strictEqual(count(env, '/settings/jobs/fragment'), 1, 'it polls while the page is up');
  render(env);
  t.runAll();
  await flush();
  assert.strictEqual(count(env, '/settings/jobs/fragment'), 1, 'no poll after the page went');
  assert.strictEqual(t.pending(), 0, 'nothing left scheduled');
});

test('settings: a jobs refresh in flight when the page goes does not reschedule', async () => {
  const t = fakeTimers();
  let release;
  const gate = new Promise((r) => { release = r; });
  const calls = [];
  const fetch = async (url) => { calls.push({ url: String(url) }); await gate; return { ok: true, text: async () => '' }; };
  fetch.calls = calls;
  const dir = templateScript('settings.html', "'/settings/jobs/fragment'");
  const env = loadController('page.js', {
    dir,
    html: '<!DOCTYPE html><html><body><div id="jobs-container"><span class="badge-running"></span></div></body></html>',
    stubs: { fetch, setTimeout: t.setTimeout, clearTimeout: t.clearTimeout },
  });
  t.runAll(); // the refresh starts and waits on its reply
  await flush();
  assert.strictEqual(calls.length, 1, 'a refresh is in flight');
  render(env);
  release();
  await flush();
  assert.strictEqual(t.pending(), 0, 'the late reply schedules nothing');
});

// --- the match-review pages' document click listener ---

for (const file of ['tv_match_review.html', 'movie_match_review.html']) {
  test(`${file}: the outside-click listener goes on a render that was never cached (Approve, Skip)`, () => {
    const dir = templateScript(file, 'closeDropdowns');
    const env = loadController('page.js', { dir, html: '<!DOCTYPE html><html><body></body></html>' });
    render(env);
    // The next page's dropdown must be left alone by this page's listener.
    const results = env.document.createElement('div');
    results.className = 'tv-match-search-results';
    results.style.display = 'block';
    env.document.body.appendChild(results);
    env.document.body.click();
    assert.strictEqual(results.style.display, 'block', 'the old page\'s listener is gone');
  });
}
