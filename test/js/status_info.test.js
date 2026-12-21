// Tests for web/static/status_info.js — a status pill's popup. jsdom drives the
// real controller: a click on a pill inside a card's link opens the popup
// instead of following the link, the fragment from the pill's URL fills it,
// and Close hands the ring back to the card.

const { test } = require('node:test');
const assert = require('node:assert');
const { loadController, flush } = require('./harness');

const PAGE = `
<a id="card" href="/tv/series/7"><span class="status-pills" data-pill-info="/tv/status?series=7"><span class="status-pill">Returning</span></span></a>
<a id="plain" href="/tv/series/8">no pills</a>
<div id="pill-modal" class="playlist-modal hidden" data-couch-overlay>
  <div class="playlist-panel">
    <button id="pill-close" type="button" data-couch-dismiss>Close</button>
    <div id="pill-body"></div>
  </div>
</div>`;

function boot(fetchFn) {
  const calls = [];
  const env = loadController('status_info.js', {
    html: `<!DOCTYPE html><html><body>${PAGE}</body></html>`,
    url: 'http://localhost/tv',
    stubs: {
      fetch: async (url) => {
        calls.push(String(url));
        return fetchFn ? fetchFn(url) : { ok: true, text: async () => '<strong id="pill-title">Show</strong><p>Every episode that has aired is here.</p>' };
      },
    },
  });
  env.calls = calls;
  // Count what the card's link would have done: a bubbling click listener,
  // the place Turbo and the browser act.
  env.followed = 0;
  env.document.addEventListener('click', (e) => { if (e.target.closest('a')) { env.followed++; e.preventDefault(); } });
  return env;
}

const click = (env, el) => {
  const ev = new env.window.MouseEvent('click', { bubbles: true, cancelable: true });
  el.dispatchEvent(ev);
  return ev;
};

test('clicking a pill opens its popup instead of the card', async () => {
  const env = boot();
  const doc = env.document;
  const ev = click(env, doc.querySelector('.status-pill'));
  assert.ok(ev.defaultPrevented, 'the link is not followed');
  assert.strictEqual(env.followed, 0, 'the click never reaches the link');
  assert.ok(!doc.getElementById('pill-modal').classList.contains('hidden'), 'popup shown');
  assert.strictEqual(doc.activeElement, doc.getElementById('pill-close'), 'the ring lands on Close');
  await flush();
  assert.deepStrictEqual(env.calls, ['/tv/status?series=7']);
  assert.match(doc.getElementById('pill-body').textContent, /Every episode that has aired is here/);

  click(env, doc.getElementById('pill-close'));
  assert.ok(doc.getElementById('pill-modal').classList.contains('hidden'), 'Close hides it');
  assert.strictEqual(doc.activeElement, doc.getElementById('card'), 'the ring goes back to the card');
});

test('the rest of the card still follows its link', () => {
  const env = boot();
  click(env, env.document.getElementById('plain'));
  assert.strictEqual(env.followed, 1);
  assert.strictEqual(env.calls.length, 0, 'no popup fetch');
  assert.ok(env.document.getElementById('pill-modal').classList.contains('hidden'));
});

test('a failed fetch says so in the popup', async () => {
  const env = boot(() => ({ ok: false, text: async () => '' }));
  click(env, env.document.querySelector('.status-pill'));
  await flush();
  assert.strictEqual(env.document.getElementById('pill-body').textContent, "Couldn't load the details.");
});

test('leaving the page closes the popup', () => {
  const env = boot();
  click(env, env.document.querySelector('.status-pill'));
  env.document.dispatchEvent(new env.window.Event('turbo:before-render'));
  assert.ok(env.document.getElementById('pill-modal').classList.contains('hidden'));
});
