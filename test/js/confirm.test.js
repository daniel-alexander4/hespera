// Tests for web/static/confirm.js — the app's own confirm overlay for
// destructive forms (form[data-confirm]), replacing the browser's confirm()
// whose OK had the focus. jsdom drives the real controller: a submit opens the
// overlay instead of posting, the ring starts on Cancel, Cancel (what Enter on
// the default focus presses) never submits, and OK submits exactly once.

const { test } = require('node:test');
const assert = require('node:assert');
const { loadController } = require('./harness');

const PAGE = `
<form id="del" method="post" action="/music/playlist/delete"
      data-confirm="Delete this playlist?" data-confirm-detail="The songs themselves are untouched." data-confirm-ok="Delete">
  <input type="hidden" name="id" value="7" />
  <button id="del-btn" type="submit">Delete</button>
</form>
<form id="plain" method="post" action="/music/playlist/rename"><button id="plain-btn" type="submit">Rename</button></form>
<div id="confirm-modal" class="playlist-modal hidden" data-couch-overlay>
  <div class="playlist-panel">
    <div class="plpick-head">
      <strong id="confirm-title"></strong>
      <button id="confirm-cancel" type="button" data-couch-dismiss>Cancel</button>
    </div>
    <p id="confirm-detail" hidden></p>
    <button id="confirm-ok" type="button">OK</button>
  </div>
</div>`;

// Boot with a stand-in for Turbo: a bubbling document submit listener that
// counts what would have been sent and stops jsdom's (unimplemented) navigation.
function boot() {
  const env = loadController('confirm.js', {
    html: `<!DOCTYPE html><html><body>${PAGE}</body></html>`,
    url: 'http://localhost/music/playlist?id=7',
  });
  env.sent = [];
  env.document.addEventListener('submit', (e) => {
    env.sent.push(e.target.id);
    e.preventDefault();
  });
  return env;
}
const $ = (env, id) => env.document.getElementById(id);
const isOpen = (env) => !$(env, 'confirm-modal').classList.contains('hidden');

test('submitting a data-confirm form opens the overlay instead of posting, ring on Cancel', () => {
  const env = boot();
  $(env, 'del').requestSubmit($(env, 'del-btn'));
  assert.deepStrictEqual(env.sent, [], 'nothing reaches Turbo before OK');
  assert.ok(isOpen(env), 'overlay open');
  assert.strictEqual($(env, 'confirm-title').textContent, 'Delete this playlist?');
  assert.strictEqual($(env, 'confirm-detail').textContent, 'The songs themselves are untouched.');
  assert.strictEqual($(env, 'confirm-detail').hidden, false);
  assert.strictEqual($(env, 'confirm-ok').textContent, 'Delete');
  assert.strictEqual(env.document.activeElement.id, 'confirm-cancel', 'the default focus is the safe choice');
});

test('Enter on the default focus (Cancel) closes without submitting and hands the ring back', () => {
  const env = boot();
  $(env, 'del').requestSubmit($(env, 'del-btn'));
  env.document.activeElement.click(); // what Enter/OK does to a focused button
  assert.deepStrictEqual(env.sent, [], 'cancel never submits');
  assert.ok(!isOpen(env), 'overlay closed');
  assert.strictEqual(env.document.activeElement.id, 'del-btn', 'ring back on the button that opened it');
  // A stray OK after the cancel has nothing to send.
  $(env, 'confirm-ok').click();
  assert.deepStrictEqual(env.sent, []);
});

test('OK submits the form exactly once, through a real submit event', () => {
  const env = boot();
  $(env, 'del').requestSubmit($(env, 'del-btn'));
  $(env, 'confirm-ok').click();
  assert.deepStrictEqual(env.sent, ['del'], 'one submit reaches Turbo');
  assert.ok(!isOpen(env), 'overlay closed');
  $(env, 'confirm-ok').click(); // a double click / key repeat
  assert.deepStrictEqual(env.sent, ['del'], 'no double submit');
  // And the next attempt asks again rather than sailing through.
  $(env, 'del').requestSubmit($(env, 'del-btn'));
  assert.deepStrictEqual(env.sent, ['del']);
  assert.ok(isOpen(env));
});

test('a form without data-confirm submits untouched', () => {
  const env = boot();
  $(env, 'plain').requestSubmit($(env, 'plain-btn'));
  assert.deepStrictEqual(env.sent, ['plain']);
  assert.ok(!isOpen(env));
});

test('a click on the dimmed backdrop cancels', () => {
  const env = boot();
  $(env, 'del').requestSubmit($(env, 'del-btn'));
  $(env, 'confirm-modal').click();
  assert.ok(!isOpen(env));
  assert.deepStrictEqual(env.sent, []);
});
