// Tests for web/static/couch.js — the remote/keyboard navigation layer (always
// on; couch mode is display-only). jsdom drives the real IIFE through
// dispatched keydown events. These cover the Back button's staged walk-up
// (overlay/menu guards, subtab-panel → menu bar, then navigation — on the TV,
// where the breadcrumb is hidden, up to the page's parent; elsewhere Home, the
// breadcrumb being the way up — never a history-retrace; typing guard,
// broadened keycodes) and always-on. EVERY back key reaches the navigation
// stage, Escape included, so the remote behaves the same whatever keycode the
// dongle emits.
// What jsdom can't model — the visible()/overlay-dismiss path and spatial
// arrow focus both need real layout (getBoundingClientRect) — stays in the
// Playwright/manual smoke.

const { test } = require('node:test');
const assert = require('node:assert');
const { loadController } = require('./harness');

// Boot couch.js in a fresh window. `couch` toggles the tv scale class (the
// focusFirst gate), `body` is
// the page content, and we stub Turbo.visit + spy history.back to observe where
// a Back press sends the user.
function boot({ body = '', url = 'http://localhost/music/album/1', couch = true } = {}) {
  const html = `<!DOCTYPE html><html${couch ? ' data-scale="tv"' : ''}><body>${body}</body></html>`;
  const visited = [];
  const env = loadController('couch.js', {
    html,
    url,
    stubs: { Turbo: { visit: (u) => visited.push(u) } },
  });
  const backCalls = [];
  Object.defineProperty(env.window.history, 'back', { configurable: true, value: () => backCalls.push(1) });
  env.visited = visited;
  env.backCalls = backCalls;
  return env;
}

function pressKey(env, key, target) {
  const t = target || env.document;
  t.dispatchEvent(new env.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
}

const breadcrumb = (hrefs) =>
  `<nav class="breadcrumb"><ol>${hrefs.map((h) => `<li><a href="${h}">x</a></li>`).join('')}</ol></nav>`;

test('off the TV Back goes Home from a normal page (the breadcrumb on screen is the way up)', () => {
  const env = boot({ body: breadcrumb(['/', '/music', '/music/artist/1']), couch: false });
  pressKey(env, 'BrowserBack');
  assert.deepStrictEqual(env.visited, ['/'], 'Back navigates Home via Turbo');
  assert.strictEqual(env.backCalls.length, 0, 'no history.back — Back is Home, not a retrace');
});

test('on the TV Back climbs to the breadcrumb parent (the trail is hidden there)', () => {
  const env = boot({ body: breadcrumb(['/', '/music', '/music/artist/1']) });
  pressKey(env, 'BrowserBack');
  assert.deepStrictEqual(env.visited, ['/music/artist/1'], 'the last crumb is the immediate parent');
  assert.strictEqual(env.backCalls.length, 0, 'no history.back — a climb, not a retrace');
});

test('every back keycode takes the same step — Escape included (dongles differ)', () => {
  for (const key of ['Backspace', 'Escape', 'BrowserBack', 'GoBack']) {
    const tv = boot({ body: breadcrumb(['/', '/music']) });
    pressKey(tv, key);
    assert.deepStrictEqual(tv.visited, ['/music'], `tv, key ${key}`);
    assert.strictEqual(tv.backCalls.length, 0, `tv, key ${key}`);
    const desk = boot({ body: breadcrumb(['/', '/music']), couch: false });
    pressKey(desk, key);
    assert.deepStrictEqual(desk.visited, ['/'], `desktop, key ${key}`);
  }
});

test('on the TV a player climbs to its [data-couch-parent] link; with none it goes Home', () => {
  const player = boot({
    body: '<div class="tv-player-page"><h1><a href="/tv/series/7">Show</a></h1>' +
      '<h2><a href="/tv/season/?series=7&season=2" data-couch-parent>S02</a></h2></div>',
    url: 'http://localhost/tv/player',
  });
  pressKey(player, 'BrowserBack');
  assert.deepStrictEqual(player.visited, ['/tv/season/?series=7&season=2']);
  // A breadcrumb wins over a parent link: the trail is the page's own answer.
  const both = boot({ body: breadcrumb(['/', '/books']) + '<a href="/x" data-couch-parent>x</a>' });
  pressKey(both, 'BrowserBack');
  assert.deepStrictEqual(both.visited, ['/books']);
  const bare = boot({ body: '<div class="tv-player-page"></div>', url: 'http://localhost/tv/player' });
  pressKey(bare, 'BrowserBack');
  assert.deepStrictEqual(bare.visited, ['/'], 'no parent anywhere → Home');
  assert.strictEqual(bare.backCalls.length, 0);
});

test('off the TV an item page climbs to where it is listed; a list page still goes Home', () => {
  const item = boot({ body: breadcrumb(['/', '/free', '/free/textbooks']).replace('class="breadcrumb"', 'class="breadcrumb" data-couch-climb'), url: 'http://localhost/book/reader?id=3', couch: false });
  pressKey(item, 'Escape');
  assert.deepStrictEqual(item.visited, ['/free/textbooks'], 'a textbook goes back to Textbooks');
  const list = boot({ body: breadcrumb(['/', '/free']), url: 'http://localhost/free/textbooks', couch: false });
  pressKey(list, 'Escape');
  assert.deepStrictEqual(list.visited, ['/'], 'a page with no climb mark keeps the Home shortcut');
});

test('climbing to the top ends at Home, where Back stops (no ping-pong)', () => {
  const env = boot({ body: breadcrumb(['/']), url: 'http://localhost/music' });
  pressKey(env, 'BrowserBack');
  assert.deepStrictEqual(env.visited, ['/']);
  const home = boot({ body: breadcrumb(['/']), url: 'http://localhost/' });
  pressKey(home, 'BrowserBack');
  assert.strictEqual(home.visited.length, 0, 'Back on Home does nothing, even with a trail in the DOM');
  assert.strictEqual(home.backCalls.length, 0);
});

test('Back on the root page is a no-op (already Home — no duplicate entry, no navigation)', () => {
  const env = boot({ body: '<h1>Home</h1>', url: 'http://localhost/' });
  pressKey(env, 'BrowserBack');
  assert.strictEqual(env.visited.length, 0, 'already Home — no Turbo.visit');
  assert.strictEqual(env.backCalls.length, 0, 'and no history.back');
});

test('Backspace inside a text field edits text, never navigates', () => {
  const env = boot({ body: breadcrumb(['/', '/music']) + '<input id="q" />' });
  pressKey(env, 'Backspace', env.document.getElementById('q'));
  assert.strictEqual(env.visited.length, 0);
  assert.strictEqual(env.backCalls.length, 0);
});

test('Escape inside a text field parks it — the ring stays, nothing navigates', () => {
  const env = boot({ body: breadcrumb(['/', '/music']) + '<input id="q" />' });
  const input = env.document.getElementById('q');
  input.focus();
  assert.strictEqual(env.document.activeElement, input);
  pressKey(env, 'Escape', input);
  // Parked, not blurred: a blur dropped focus to <body> and the next arrow
  // restarted at the top of the page.
  assert.strictEqual(env.document.activeElement, input, 'focus stays on the field');
  assert.ok(input.hasAttribute('data-couch-parked'), 'the field is parked');
  assert.strictEqual(env.visited.length, 0); // first press only stops typing — no navigation
  assert.strictEqual(env.backCalls.length, 0);
  // The next press (parked, nothing to dismiss) reaches the navigation stage:
  // on the TV, the parent.
  pressKey(env, 'Escape', input);
  assert.deepStrictEqual(env.visited, ['/music']);
});

test('navigation is always on — Back works without the tv scale class', () => {
  const env = boot({ body: breadcrumb(['/', '/music']), couch: false });
  pressKey(env, 'BrowserBack');
  assert.deepStrictEqual(env.visited, ['/']);
});

test('Back from inside a subtab panel focuses the menu bar, second press goes back', () => {
  const env = boot({
    body:
      breadcrumb(['/']) +
      '<div class="subtabs"><button class="subtab active" data-tab="artists">Artists</button></div>' +
      '<div id="tab-artists" class="subtab-panel active"><a id="card" href="/music/artist/1">card</a></div>',
    url: 'http://localhost/music',
  });
  const card = env.document.getElementById('card');
  card.focus();
  pressKey(env, 'Escape', card);
  assert.strictEqual(env.visited.length, 0, 'first press must not navigate');
  assert.strictEqual(env.backCalls.length, 0, 'first press must not navigate');
  assert.strictEqual(env.document.activeElement.className, 'subtab active');
  // The ladder's next rung: a second Back press (any keycode) climbs to the
  // parent — here Home, /music's only crumb.
  pressKey(env, 'Escape', env.document.activeElement);
  assert.deepStrictEqual(env.visited, ['/'], 'second Back press climbs');
});

const fullscreen = (env, on = true) =>
  Object.defineProperty(env.document, 'fullscreenElement', { configurable: true, value: on ? env.document.documentElement : null });
const PLAYER = '<div class="tv-player-page"><h1><a href="/tv/series/7">Show</a></h1>' +
  '<h2><a href="/tv/season/?series=7&season=2" data-couch-parent>S02</a></h2></div>';

test('off the TV, Escape in fullscreen is the browser\'s (exits fullscreen, no navigation)', () => {
  const env = boot({ body: PLAYER, url: 'http://localhost/tv/player', couch: false });
  fullscreen(env);
  pressKey(env, 'Escape');
  assert.strictEqual(env.visited.length, 0);
  assert.strictEqual(env.backCalls.length, 0);
});

test('off the TV, a player climbs to its parent (an episode to its season), not Home', () => {
  const env = boot({ body: PLAYER, url: 'http://localhost/tv/player', couch: false });
  pressKey(env, 'Escape');
  assert.deepStrictEqual(env.visited, ['/tv/season/?series=7&season=2']);
  // The other back keys climb in fullscreen too (left alone, BrowserBack retraced history).
  const fs = boot({ body: PLAYER, url: 'http://localhost/tv/player', couch: false });
  fullscreen(fs);
  pressKey(fs, 'BrowserBack');
  assert.deepStrictEqual(fs.visited, ['/tv/season/?series=7&season=2']);
});

test('on the TV, Back in fullscreen climbs (Escape is the remote\'s Back)', () => {
  const env = boot({ body: PLAYER, url: 'http://localhost/tv/player' });
  fullscreen(env);
  pressKey(env, 'Escape');
  assert.deepStrictEqual(env.visited, ['/tv/season/?series=7&season=2']);
});

test('on the TV, leaving fullscreen with no Back key seen is the Back press', () => {
  const fire = (env) => { fullscreen(env, false); env.document.dispatchEvent(new env.window.Event('fullscreenchange')); };
  const env = boot({ body: PLAYER, url: 'http://localhost/tv/player' });
  fire(env);
  assert.deepStrictEqual(env.visited, ['/tv/season/?series=7&season=2'], 'the browser took Escape: climb anyway');
  // The app's own full-screen button left it: stay.
  const own = boot({ body: PLAYER, url: 'http://localhost/tv/player' });
  own.window.__hesperaFsSelfExit = Date.now();
  fire(own);
  assert.strictEqual(own.visited.length, 0, 'own button');
  // The Back key did arrive (and was handled): one visit, not two.
  const both = boot({ body: PLAYER, url: 'http://localhost/tv/player' });
  fullscreen(both);
  pressKey(both, 'Escape');
  fire(both);
  assert.strictEqual(both.visited.length, 1, 'keydown and the fallback never both climb');
  // A full page load (Up Next) leaving fullscreen is not a Back press.
  const leaving = boot({ body: PLAYER, url: 'http://localhost/tv/player' });
  leaving.window.dispatchEvent(new leaving.window.Event('beforeunload'));
  fire(leaving);
  assert.strictEqual(leaving.visited.length, 0, 'unloading');
  // Off the TV, leaving fullscreen is only leaving fullscreen.
  const desk = boot({ body: PLAYER, url: 'http://localhost/tv/player', couch: false });
  fire(desk);
  assert.strictEqual(desk.visited.length, 0, 'desktop');
  // Entering fullscreen is nothing.
  const enter = boot({ body: PLAYER, url: 'http://localhost/tv/player' });
  fullscreen(enter);
  enter.document.dispatchEvent(new enter.window.Event('fullscreenchange'));
  assert.strictEqual(enter.visited.length, 0, 'entering');
});

test('mouse movement sets using-mouse; a handled key clears it', () => {
  const env = boot({ body: breadcrumb(['/', '/music']) });
  env.document.dispatchEvent(new env.window.MouseEvent('mousemove', { bubbles: true }));
  assert.ok(env.document.documentElement.classList.contains('using-mouse'));
  pressKey(env, 'Escape');
  assert.ok(!env.document.documentElement.classList.contains('using-mouse'));
});

// --- Engage protocol: Enter captures a select/range/[data-couch-capture]
// control's arrows, Enter/Back/blur release. Unengaged controls are transparent.

function pressOn(env, el, key) {
  const e = new env.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
  el.dispatchEvent(e);
  return e;
}

test('an unengaged select is transparent: arrows are consumed for focus moves, not option cycling', () => {
  const env = boot({ body: '<select id="s"><option>a</option><option>b</option></select><a href="/x">x</a>' });
  const sel = env.document.getElementById('s');
  sel.focus();
  const e = pressOn(env, sel, 'ArrowDown');
  assert.strictEqual(e.defaultPrevented, true, 'couch takes the arrow (focus move), not the select');
  assert.strictEqual(sel.hasAttribute('data-couch-engaged'), false);
});

test('Enter toggles engagement on a select; engaged arrows stay native', () => {
  const env = boot({ body: '<select id="s"><option>a</option><option>b</option></select>' });
  const sel = env.document.getElementById('s');
  sel.focus();
  pressOn(env, sel, 'Enter');
  assert.strictEqual(sel.hasAttribute('data-couch-engaged'), true, 'Enter engages');
  const arrow = pressOn(env, sel, 'ArrowDown');
  assert.strictEqual(arrow.defaultPrevented, false, 'engaged: the control owns the arrows');
  pressOn(env, sel, 'Enter');
  assert.strictEqual(sel.hasAttribute('data-couch-engaged'), false, 'Enter again releases');
});

// An engaged select PREVIEWS with the arrows: the browser fires a change per
// arrow step, and each one is a real commit for the app (the media player
// re-opens a playback session per change — a burn-in subtitle restarts a
// server-side transcode). couch swallows those and re-emits one at release.
// jsdom does not implement native select key behavior, so the tests dispatch the
// `change` the browser would fire; that is the event couch has to coalesce.

function selectFixture() {
  return '<select id="s"><option value="0">off</option><option value="1">a</option><option value="2">b</option></select>';
}
function changeSpy(env, el) {
  const seen = [];
  el.addEventListener('change', () => seen.push(el.value));
  return seen;
}

test('an engaged select swallows its per-step changes and commits ONE on release', () => {
  const env = boot({ body: selectFixture() });
  const sel = env.document.getElementById('s');
  const seen = changeSpy(env, sel);
  sel.focus();
  pressOn(env, sel, 'Enter'); // engage

  // Two arrow steps — the browser would fire a change on each.
  sel.value = '1';
  sel.dispatchEvent(new env.window.Event('change', { bubbles: true }));
  sel.value = '2';
  sel.dispatchEvent(new env.window.Event('change', { bubbles: true }));
  assert.deepStrictEqual(seen, [], 'no change escapes while the arrows are previewing');

  pressOn(env, sel, 'Enter'); // release = commit
  assert.deepStrictEqual(seen, ['2'], 'exactly one change, carrying the committed value');
});

test('Back commits an engaged select too (release is release, whichever key)', () => {
  const env = boot({ body: breadcrumb(['/', '/music']) + selectFixture() });
  const sel = env.document.getElementById('s');
  const seen = changeSpy(env, sel);
  sel.focus();
  pressOn(env, sel, 'Enter');
  sel.value = '1';
  sel.dispatchEvent(new env.window.Event('change', { bubbles: true }));
  pressOn(env, sel, 'Escape');
  assert.deepStrictEqual(seen, ['1'], 'Back commits the previewed pick');
  assert.strictEqual(env.visited.length, 0, 'the releasing press does not also navigate');
});

test('releasing an engaged select that never moved fires nothing', () => {
  const env = boot({ body: selectFixture() });
  const sel = env.document.getElementById('s');
  const seen = changeSpy(env, sel);
  sel.focus();
  pressOn(env, sel, 'Enter');
  pressOn(env, sel, 'Enter'); // engage then release, no arrows
  assert.deepStrictEqual(seen, [], 'no phantom commit — a no-op engagement reloads nothing');
});

test('an unengaged select\'s change passes straight through (the mouse path)', () => {
  const env = boot({ body: selectFixture() });
  const sel = env.document.getElementById('s');
  const seen = changeSpy(env, sel);
  sel.value = '1';
  sel.dispatchEvent(new env.window.Event('change', { bubbles: true }));
  assert.deepStrictEqual(seen, ['1'], 'a mouse pick is never coalesced');
});

test('an engaged RANGE is not coalesced — its per-step change is the point', () => {
  const env = boot({ body: '<input id="v" type="range" min="0" max="10" />' });
  const range = env.document.getElementById('v');
  const seen = [];
  range.addEventListener('change', () => seen.push(range.value));
  range.focus();
  pressOn(env, range, 'Enter');
  range.value = '5';
  range.dispatchEvent(new env.window.Event('change', { bubbles: true }));
  assert.deepStrictEqual(seen, ['5'], 'volume/seek must track the arrow live');
});

test('Back on an engaged control releases it without navigating; the next Back navigates', () => {
  const env = boot({ body: breadcrumb(['/', '/music']) + '<input id="v" type="range" min="0" max="1" />' });
  const range = env.document.getElementById('v');
  range.focus();
  pressOn(env, range, 'Enter');
  assert.strictEqual(range.hasAttribute('data-couch-engaged'), true, 'range engages via Enter');
  pressOn(env, range, 'Escape');
  assert.strictEqual(range.hasAttribute('data-couch-engaged'), false, 'Back releases');
  assert.strictEqual(env.backCalls.length, 0, 'the releasing press does not navigate');
  // Once released, the next Back press navigates as usual (on the TV, up).
  pressOn(env, range, 'Escape');
  assert.deepStrictEqual(env.visited, ['/music'], 'once released, Back climbs as usual');
  assert.strictEqual(env.backCalls.length, 0);
});

test('a [data-couch-capture] widget joins the protocol', () => {
  const env = boot({ body: '<div id="w" tabindex="0" data-couch-capture></div>' });
  const w = env.document.getElementById('w');
  w.focus();
  const before = pressOn(env, w, 'ArrowLeft');
  assert.strictEqual(before.defaultPrevented, true, 'unengaged: couch takes the arrow');
  pressOn(env, w, 'Enter');
  assert.strictEqual(w.hasAttribute('data-couch-engaged'), true);
  const after = pressOn(env, w, 'ArrowLeft');
  assert.strictEqual(after.defaultPrevented, false, 'engaged: the widget owns the arrows');
});

test('leaving an engaged control releases it (focusout)', () => {
  const env = boot({ body: '<select id="s"><option>a</option></select><a id="x" href="/x">x</a>' });
  const sel = env.document.getElementById('s');
  sel.focus();
  pressOn(env, sel, 'Enter');
  assert.strictEqual(sel.hasAttribute('data-couch-engaged'), true);
  env.document.getElementById('x').focus();
  assert.strictEqual(sel.hasAttribute('data-couch-engaged'), false, 'blur released it');
});

test('Enter on a checkbox toggles it instead of submitting the enclosing form', () => {
  const env = boot({ body: '<form><input id="c" type="checkbox" /><button type="submit">Save</button></form>' });
  const box = env.document.getElementById('c');
  box.focus();
  const e = pressOn(env, box, 'Enter');
  assert.strictEqual(box.checked, true, 'Enter toggled the checkbox');
  assert.strictEqual(e.defaultPrevented, true, 'implicit form submission suppressed');
  pressOn(env, box, 'Enter');
  assert.strictEqual(box.checked, false, 'Enter toggles both ways');
});

test('arrows in a text input stay native (caret), and in a checkbox they move focus', () => {
  const env = boot({ body: '<input id="t" type="text" /><input id="c" type="checkbox" />' });
  const text = env.document.getElementById('t');
  text.focus();
  assert.strictEqual(pressOn(env, text, 'ArrowLeft').defaultPrevented, false, 'text input keeps its caret arrows');
  const box = env.document.getElementById('c');
  box.focus();
  assert.strictEqual(pressOn(env, box, 'ArrowLeft').defaultPrevented, true, 'checkbox arrows are focus moves, not dead keys');
});

test('focusFirst lands on the active subtab under remote/keyboard modality (Recent on arrival)', () => {
  const env = boot({
    body:
      breadcrumb(['/']) +
      '<a id="early" href="/x">earlier control</a>' +
      '<div class="subtabs"><button class="subtab active" data-tab="recent">Recent</button><button class="subtab" data-tab="artists">Artists</button></div>' +
      '<div id="tab-recent" class="subtab-panel active"></div>',
    url: 'http://localhost/music',
  });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  assert.strictEqual(env.document.activeElement.textContent, 'Recent', 'ring lands on the active subtab, not the first control');

  // Modality, not scale: a remote on a `large` (or desktop) display still gets
  // the subtab anchor — using-mouse is absent when the visit was key-driven.
  const remote = boot({
    body: '<div class="subtabs"><button class="subtab active" data-tab="recent">Recent</button></div>',
    url: 'http://localhost/music',
    couch: false,
  });
  remote.document.dispatchEvent(new remote.window.Event('turbo:load'));
  assert.strictEqual(remote.document.activeElement.textContent, 'Recent', 'keyboard modality gets the anchor at any scale');

  // A mouse-driven visit (using-mouse persists on <html> across body swaps) is
  // never focus-stolen below tv scale.
  const mouse = boot({
    body: '<div class="subtabs"><button class="subtab active" data-tab="recent">Recent</button></div>',
    url: 'http://localhost/music',
    couch: false,
  });
  mouse.document.dispatchEvent(new mouse.window.MouseEvent('mousemove', { bubbles: true }));
  mouse.document.dispatchEvent(new mouse.window.Event('turbo:load'));
  assert.strictEqual(mouse.document.activeElement, mouse.document.body, 'mouse modality never steals focus');
});

// jsdom reports no layout (getBoundingClientRect → 0, offsetParent → null), so
// couch's visible() filters every candidate out and the content-focus path can't
// run. Give the elements layout so the real focusFirst logic is exercised.
function stubLayout(env) {
  const proto = env.window.HTMLElement.prototype;
  Object.defineProperty(proto, 'offsetParent', { configurable: true, get() { return this.parentNode; } });
  proto.getBoundingClientRect = function () { return { width: 10, height: 10, top: 0, left: 0, right: 10, bottom: 10 }; };
}

test('focusFirst anchors the home dashboard on the Music card at any scale, modality-gated', () => {
  // Mirrors the real home.html: the utility cluster (clock, version pill,
  // search) precedes the cards inside <main>, so a generic first-in-content rule
  // would land the ring on the pill. The fixture carries it for that reason.
  const homeBody = '<main>' +
    '<div class="page-header home-header"><div class="home-utils">' +
    '<button id="update-pill">v0</button>' +
    '<button data-search-open>search</button>' +
    '</div></div>' +
    '<div class="card-grid">' +
    '<a href="/music" class="card"><h3>Music</h3></a>' +
    '<a href="/tv" class="card"><h3>TV Shows</h3></a></div></main>';

  // Desktop scale (no subtab bar) + keyboard modality → the Music card gets the
  // ring, even though non-home pages only auto-focus content at tv scale.
  const key = boot({ body: homeBody, url: 'http://localhost/', couch: false });
  stubLayout(key);
  key.document.dispatchEvent(new key.window.Event('turbo:load'));
  assert.strictEqual(key.document.activeElement.getAttribute('href'), '/music', 'Music card focused on a keyboard/remote home start');

  // A mouse-driven session returning home is never focus-stolen.
  const mouse = boot({ body: homeBody, url: 'http://localhost/', couch: false });
  stubLayout(mouse);
  mouse.document.dispatchEvent(new mouse.window.MouseEvent('mousemove', { bubbles: true }));
  mouse.document.dispatchEvent(new mouse.window.Event('turbo:load'));
  assert.strictEqual(mouse.document.activeElement, mouse.document.body, 'mouse modality never steals focus on home');

  // Regression: a NON-home page at desktop scale still auto-focuses nothing (the
  // home bypass must not leak to other routes).
  const other = boot({ body: '<main><a href="/x" id="x">x</a></main>', url: 'http://localhost/music/album/1', couch: false });
  stubLayout(other);
  other.document.dispatchEvent(new other.window.Event('turbo:load'));
  assert.strictEqual(other.document.activeElement, other.document.body, 'non-home desktop page is not focus-stolen');
});

// ---- Home key --------------------------------------------------------------
// The remote's Home button. The Flirc emits Alt+Home (key 'Home'); other dongles
// send BrowserHome/GoHome, so all three are handled, modifiers ignored.
const homeMarkup = '<main>' +
  '<div class="page-header home-header"><div class="home-utils"><button id="update-pill">v0</button></div></div>' +
  '<div class="card-grid"><a href="/music" class="card">Music</a><a href="/tv" class="card">TV</a></div></main>';

test('every home keycode goes Home in one press, from anywhere', () => {
  for (const key of ['Home', 'BrowserHome', 'GoHome']) {
    const env = boot({ body: breadcrumb(['/', '/music', '/music/artist/1']) });
    pressKey(env, key);
    assert.deepStrictEqual(env.visited, ['/'], `key ${key} navigates Home via Turbo`);
  }
});

test('Home skips the Back ladder: it leaves a subtab panel for home, not the menu bar', () => {
  const env = boot({
    body: '<div class="subtabs"><button class="subtab active">Recent</button></div>' +
      '<div class="subtab-panel"><a href="/x" id="inpanel">x</a></div>',
    url: 'http://localhost/music',
  });
  env.document.getElementById('inpanel').focus();
  pressKey(env, 'Home', env.document.getElementById('inpanel'));
  assert.deepStrictEqual(env.visited, ['/'], 'one press goes home from inside a panel');
});

test('Home already on the root page focuses the Music card without navigating', () => {
  const env = boot({ body: homeMarkup, url: 'http://localhost/' });
  env.document.getElementById('update-pill').focus();
  pressKey(env, 'Home', env.document.getElementById('update-pill'));
  assert.deepStrictEqual(env.visited, [], 'no duplicate history entry when already home');
  assert.strictEqual(env.document.activeElement.getAttribute('href'), '/music', 'ring lands on the Music card');
});

test('Home inside a text field moves the caret, never navigates', () => {
  const env = boot({ body: '<input type="text" id="q">', url: 'http://localhost/music' });
  const input = env.document.getElementById('q');
  input.focus();
  pressKey(env, 'Home', input);
  assert.deepStrictEqual(env.visited, [], 'Home stays native while typing');
  assert.strictEqual(env.document.activeElement.id, 'q', 'field keeps focus');
});

test('Home on an engaged control stays native (the control owns its keys)', () => {
  const env = boot({ body: '<input type="range" id="vol">', url: 'http://localhost/music' });
  const range = env.document.getElementById('vol');
  range.focus();
  pressKey(env, 'Enter', range); // engage
  assert.ok(range.hasAttribute('data-couch-engaged'), 'engaged');
  pressKey(env, 'Home', range);
  assert.deepStrictEqual(env.visited, [], 'engaged control keeps Home');
});

test('focusFirst yields to an anchor another controller already set', () => {
  const env = boot({
    body: '<button id="pre">preset</button>' +
      '<div class="subtabs"><button class="subtab active" data-tab="recent">Recent</button></div>',
    url: 'http://localhost/music',
    couch: false,
  });
  env.document.getElementById('pre').focus();
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  assert.strictEqual(env.document.activeElement.id, 'pre',
    'a pre-set anchor (e.g. the media player focusing play/pause) is never stolen');
});

// ---- Parked text fields: the ring walks THROUGH a text field ----------------
// jsdom has no layout, so these give each element a fixed box (offsetParent +
// getBoundingClientRect) and let couch.js's real move() run on it.
function withLayout(env, boxes) {
  const proto = env.window.HTMLElement.prototype;
  Object.defineProperty(proto, 'offsetParent', { configurable: true, get() { return this.ownerDocument.body; } });
  proto.getBoundingClientRect = function () {
    const b = boxes[this.id] || { x: 0, y: 0, w: 0, h: 0 };
    return { left: b.x, top: b.y, right: b.x + b.w, bottom: b.y + b.h, width: b.w, height: b.h, x: b.x, y: b.y };
  };
  proto.scrollIntoView = () => {};
}

// Three stacked rows: a tab, a search box, a card.
function stacked() {
  const env = boot({
    body: '<main><a id="tab" href="/books/free">Free books</a>' +
      '<form id="f"><input id="q" type="search" /></form>' +
      '<a id="card" href="/books/view?id=1">Card</a></main>',
    url: 'http://localhost/books/free',
  });
  withLayout(env, {
    tab: { x: 0, y: 0, w: 100, h: 20 },
    q: { x: 0, y: 50, w: 300, h: 20 },
    card: { x: 0, y: 100, w: 100, h: 100 },
  });
  return env;
}
const $ = (env, id) => env.document.getElementById(id);
function pressOnEl(env, el, key) {
  const ev = new env.window.KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
  el.dispatchEvent(ev);
  return ev;
}

test('a field the ring arrives at is parked, and the next arrow walks on through it', () => {
  const env = stacked();
  $(env, 'card').focus();
  pressOnEl(env, $(env, 'card'), 'ArrowUp');
  assert.strictEqual(env.document.activeElement.id, 'q', 'ring arrived at the search box');
  assert.ok($(env, 'q').hasAttribute('data-couch-parked'), 'arrival parks it');
  const ev = pressOnEl(env, $(env, 'q'), 'ArrowUp');
  assert.strictEqual(ev.defaultPrevented, true, 'the arrow is a focus move, not a caret move');
  assert.strictEqual(env.document.activeElement.id, 'tab', 'ring walked through the field');
  assert.strictEqual($(env, 'q').hasAttribute('data-couch-parked'), false, 'leaving clears the parked mark');
});

test('Enter on a parked field starts typing without submitting; then arrows are the caret again', () => {
  const env = stacked();
  let submitted = 0;
  $(env, 'f').addEventListener('submit', (e) => { submitted++; e.preventDefault(); });
  $(env, 'tab').focus();
  pressOnEl(env, $(env, 'tab'), 'ArrowDown');
  assert.strictEqual(env.document.activeElement.id, 'q');
  const enter = pressOnEl(env, $(env, 'q'), 'Enter');
  assert.strictEqual(enter.defaultPrevented, true, 'no implicit submit on the starting Enter');
  assert.strictEqual(submitted, 0);
  assert.strictEqual($(env, 'q').hasAttribute('data-couch-parked'), false, 'typing mode');
  assert.strictEqual(pressOnEl(env, $(env, 'q'), 'ArrowLeft').defaultPrevented, false, 'caret arrows are native again');
  assert.strictEqual(env.document.activeElement.id, 'q');
});

test('typing into a parked field (an input event) starts typing mode', () => {
  const env = stacked();
  $(env, 'tab').focus();
  pressOnEl(env, $(env, 'tab'), 'ArrowDown');
  $(env, 'q').value = 'c';
  $(env, 'q').dispatchEvent(new env.window.Event('input', { bubbles: true }));
  assert.strictEqual($(env, 'q').hasAttribute('data-couch-parked'), false);
  assert.strictEqual(pressOnEl(env, $(env, 'q'), 'ArrowRight').defaultPrevented, false);
});

test('a click into a parked field starts typing mode', () => {
  const env = stacked();
  $(env, 'tab').focus();
  pressOnEl(env, $(env, 'tab'), 'ArrowDown');
  $(env, 'q').dispatchEvent(new env.window.MouseEvent('mousedown', { bubbles: true }));
  assert.strictEqual($(env, 'q').hasAttribute('data-couch-parked'), false);
});

test('Backspace in a parked field never navigates (it is an edit, not Back)', () => {
  const env = stacked();
  $(env, 'tab').focus();
  pressOnEl(env, $(env, 'tab'), 'ArrowDown');
  const ev = pressOnEl(env, $(env, 'q'), 'Backspace');
  assert.strictEqual(ev.defaultPrevented, false, 'native delete');
  assert.deepStrictEqual(env.visited, [], 'no Home');
});

test('a field focused directly (click, Tab, a script) is NOT parked — typing as before', () => {
  const env = stacked();
  $(env, 'q').focus(); // the palette / autofocus / Tab path
  assert.strictEqual($(env, 'q').hasAttribute('data-couch-parked'), false);
  assert.strictEqual(pressOnEl(env, $(env, 'q'), 'ArrowUp').defaultPrevented, false, 'arrows stay the caret');
  assert.strictEqual(env.document.activeElement.id, 'q');
});

test('focusFirst landing on a text field parks it', () => {
  const env = boot({ body: '<main><input id="name" type="text" /><a id="b" href="/x">x</a></main>', url: 'http://localhost/libraries/new' });
  withLayout(env, { name: { x: 0, y: 0, w: 200, h: 20 }, b: { x: 0, y: 50, w: 50, h: 20 } });
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  assert.strictEqual(env.document.activeElement.id, 'name');
  assert.ok($(env, 'name').hasAttribute('data-couch-parked'), 'a page that opens on a form does not trap the remote');
});

// ---- Links to other sites, on the TV ----------------------------------------
// A new-tab link strands a kiosk TV (no tab strip; Back does nothing on another
// site; Home loads the browser's blank page there). At the tv scale the ring
// skips them and pressing one does nothing; at any other scale they work.
const outsideMarkup = '<main>' +
  '<a id="top" href="/books/comics">in</a>' +
  '<a id="out" href="https://example.org/" target="_blank">out</a>' +
  '<form id="outform" action="https://example.org/s" method="post" target="_blank"><button id="outbtn">go</button></form>' +
  '<a id="bottom" href="/books/sheet">in</a></main>';
const outsideBoxes = {
  top: { x: 0, y: 0, w: 50, h: 20 },
  out: { x: 0, y: 40, w: 50, h: 20 },
  outbtn: { x: 0, y: 80, w: 50, h: 20 },
  bottom: { x: 0, y: 120, w: 50, h: 20 },
};

test('on the TV the ring walks past links and forms that open another site', () => {
  const tv = boot({ body: outsideMarkup, url: 'http://localhost/books/comics' });
  withLayout(tv, outsideBoxes);
  $(tv, 'top').focus();
  pressOnEl(tv, $(tv, 'top'), 'ArrowDown');
  assert.strictEqual(tv.document.activeElement.id, 'bottom', 'the outside link and the outside form are not stops');

  const desk = boot({ body: outsideMarkup, url: 'http://localhost/books/comics', couch: false });
  withLayout(desk, outsideBoxes);
  $(desk, 'top').focus();
  pressOnEl(desk, $(desk, 'top'), 'ArrowDown');
  assert.strictEqual(desk.document.activeElement.id, 'out', 'below the tv scale an outside link is an ordinary stop');
});

test('on the TV pressing an outside link or form does nothing — and nothing downstream sees it', () => {
  const tv = boot({ body: outsideMarkup, url: 'http://localhost/books/comics' });
  const seen = [];
  tv.document.addEventListener('click', () => seen.push('click'), true);
  tv.document.addEventListener('submit', () => seen.push('submit'), true);
  // On window too: the guard must run ahead of EVERY listener whatever order
  // the scripts loaded in, and only a window-capture guard silences these.
  tv.window.addEventListener('click', () => seen.push('window click'), true);
  tv.window.addEventListener('submit', () => seen.push('window submit'), true);

  const click = new tv.window.MouseEvent('click', { bubbles: true, cancelable: true });
  $(tv, 'out').dispatchEvent(click);
  assert.strictEqual(click.defaultPrevented, true, 'the new tab never opens');
  const submit = new tv.window.Event('submit', { bubbles: true, cancelable: true });
  $(tv, 'outform').dispatchEvent(submit);
  assert.strictEqual(submit.defaultPrevented, true, 'the outside form never posts');
  assert.deepStrictEqual(seen, [], 'document listeners (Turbo, the Downloads arming) never run');

  const inside = new tv.window.MouseEvent('click', { bubbles: true, cancelable: true });
  $(tv, 'top').dispatchEvent(inside);
  assert.strictEqual(inside.defaultPrevented, false, 'a link inside Hespera still works');
  assert.deepStrictEqual(seen, ['window click', 'click']);

  const desk = boot({ body: outsideMarkup, url: 'http://localhost/books/comics', couch: false });
  const deskClick = new desk.window.MouseEvent('click', { bubbles: true, cancelable: true });
  desk.document.addEventListener('click', (e) => e.preventDefault()); // keep jsdom from navigating
  let reached = false;
  desk.document.addEventListener('click', () => { reached = true; }, true);
  $(desk, 'out').dispatchEvent(deskClick);
  assert.strictEqual(reached, true, 'below the tv scale the click goes through');
});

// A control that hides or re-renders itself while it holds the ring (a chip's
// ×, Up Next's Cancel, the jobs table's refresh) drops focus to <body>. The next
// arrow resumes at the control nearest where the ring was, not the page's first.
test('a dropped ring resumes at the control nearest where it was', () => {
  const env = boot({
    body: '<main><a id="top" href="/a">top</a><a id="mid" href="/b">mid</a>' +
      '<button id="gone">x</button><a id="low" href="/c">low</a></main>',
    url: 'http://localhost/settings',
  });
  withLayout(env, {
    top: { x: 0, y: 0, w: 100, h: 20 },
    mid: { x: 0, y: 300, w: 100, h: 20 },
    gone: { x: 0, y: 600, w: 100, h: 20 },
    low: { x: 0, y: 650, w: 100, h: 20 },
  });
  const gone = $(env, 'gone');
  gone.focus();
  gone.remove(); // what a re-render does to the focused node
  assert.strictEqual(env.document.activeElement, env.document.body, 'focus fell to <body>');
  pressKey(env, 'ArrowDown');
  assert.strictEqual(env.document.activeElement.id, 'low', 'the ring comes back beside where it was, not at the top');
});

test('with no ring yet, a first arrow still starts at the top', () => {
  const env = boot({
    body: '<main><a id="top" href="/a">top</a><a id="low" href="/c">low</a></main>',
    url: 'http://localhost/settings',
  });
  withLayout(env, { top: { x: 0, y: 0, w: 100, h: 20 }, low: { x: 0, y: 650, w: 100, h: 20 } });
  pressKey(env, 'ArrowDown');
  assert.strictEqual(env.document.activeElement.id, 'top');
});

// ---- tabindex="-1" is out of the ring (the grid pager's hidden ‹ ›) ----------
test('an Up/Down never lands on a tabindex="-1" control such as the hidden pager arrow', () => {
  // The tab bar, then the pager's Previous arrow (fixed, mid-screen left edge,
  // invisible to a remote), then the grid's first card. Without the opt-out the
  // arrow is the nearest row below the tab and takes the ring.
  const env = boot({
    body: '<main><a id="tab" href="/music">Recent</a>' +
      '<a id="prev" class="grid-pager-btn grid-pager-prev" tabindex="-1" href="/music?page=3">‹</a>' +
      '<a id="card" href="/music/artist/1">Card</a></main>',
    url: 'http://localhost/music',
  });
  withLayout(env, {
    tab: { x: 0, y: 0, w: 100, h: 20 },
    prev: { x: 0, y: 50, w: 30, h: 40 },
    card: { x: 0, y: 120, w: 100, h: 100 },
  });
  $(env, 'tab').focus();
  pressOnEl(env, $(env, 'tab'), 'ArrowDown');
  assert.strictEqual(env.document.activeElement.id, 'card', 'skipped the hidden arrow');
  pressOnEl(env, $(env, 'card'), 'ArrowUp');
  assert.strictEqual(env.document.activeElement.id, 'tab', 'and skipped it going back up');
});

// ---- data-couch-return: the ring comes back after a same-page form ----------
function playlistPage(order) {
  return '<main><ol>' + order.map((id) => '<li>' +
    `<form method="post" action="/music/playlist/move"><button id="up-${id}" type="submit" data-couch-return="up-${id}">▲</button></form>` +
    `<form method="post" action="/music/playlist/move"><button id="down-${id}" type="submit" data-couch-return="down-${id}">▼</button></form>` +
    '</li>').join('') + '</ol></main>';
}

test('after Move down reloads the page, the ring is back on the moved row\'s Move down', () => {
  const env = boot({ body: playlistPage([1, 2, 3]), url: 'http://localhost/music/playlist?id=9', couch: false });
  stubLayout(env);
  env.document.addEventListener('submit', (e) => e.preventDefault()); // stands in for Turbo
  const btn = $(env, 'down-2');
  btn.focus();
  btn.form.requestSubmit(btn);
  // The redirect re-renders the same page with row 2 moved below row 3.
  env.document.body.innerHTML = playlistPage([1, 3, 2]);
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  assert.strictEqual(env.document.activeElement.id, 'down-2', 'ring on the moved row, same button');
  // One render only: a later load of the same page starts normally.
  env.document.body.focus();
  env.document.activeElement.blur();
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  assert.strictEqual(env.document.activeElement, env.document.body, 'the remembered key is spent');
});

test('a remembered button is not restored on a different page', () => {
  const env = boot({ body: playlistPage([1, 2]), url: 'http://localhost/music/playlist?id=9', couch: false });
  stubLayout(env);
  env.document.addEventListener('submit', (e) => e.preventDefault());
  const btn = $(env, 'up-2');
  btn.form.requestSubmit(btn);
  env.window.history.replaceState(null, '', '/music/playlist?id=10');
  env.document.body.innerHTML = playlistPage([2, 1]);
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  assert.strictEqual(env.document.activeElement, env.document.body, 'another playlist starts normally');
});
