// Tests for web/static/menu_drawer.js — the media cards in a left drawer:
// what opens it, what must not (someone going for a row's ‹), and what closes it.

const { test } = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const { loadController } = require('./harness');

const PAGE = `<main>
<button id="menu-btn" aria-expanded="false">Menu</button>
<div id="menu-drawer" data-couch-overlay hidden>
  <div id="shade" data-menu-drawer-close></div>
  <nav class="menu-drawer-panel" id="panel">
    <button id="x" data-menu-drawer-close data-couch-dismiss>x</button>
    <a id="music" class="card" href="/music">Music</a>
    <a id="tv" class="card" href="/tv">TV</a>
  </nav>
</div>
<a id="c1" href="/a">1</a><a id="c2" href="/b">2</a>
<button id="prev" class="carousel-chevron-prev is-shown" tabindex="-1">‹</button>
</main><input id="search">`;
const BOXES = {
  'menu-btn': [24, 0, 80, 30], 'menu-drawer': [0, 0, 1280, 800], panel: [0, 0, 300, 800],
  x: [260, 5, 30, 30], music: [10, 50, 280, 40], tv: [10, 100, 280, 40],
  c1: [24, 200, 100, 150], c2: [140, 200, 100, 150], prev: [24, 250, 36, 48],
};

function boot() {
  const timers = [];
  const env = loadController('menu_drawer.js', {
    html: `<!DOCTYPE html><html><body>${PAGE}</body></html>`,
    url: 'http://localhost/',
    stubs: {
      setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; },
      clearTimeout: (id) => { if (id) timers[id - 1] = null; },
    },
  });
  const proto = env.window.HTMLElement.prototype;
  Object.defineProperty(proto, 'offsetParent', { configurable: true, get() { return this.closest('[hidden]') ? null : this.ownerDocument.body; } });
  proto.getBoundingClientRect = function () {
    const [x, y, w, h] = (!this.closest('[hidden]') && BOXES[this.id]) || [0, 0, 0, 0];
    return { left: x, top: y, right: x + w, bottom: y + h, width: w, height: h };
  };
  proto.scrollIntoView = () => {};
  env.window.eval(fs.readFileSync(path.join(__dirname, '../../web/static/couch.js'), 'utf8'));
  const $ = (id) => env.document.getElementById(id);
  return {
    $, doc: env.document,
    open: () => !$('menu-drawer').hidden && $('menu-drawer').classList.contains('is-open'),
    ring: () => env.document.activeElement.id,
    move: (x, y, init) => env.document.body.dispatchEvent(new env.window.MouseEvent('mousemove', { bubbles: true, clientX: x, clientY: y, ...init })),
    // Run what is due within ms of now; later timers stay.
    wait: (ms) => timers.forEach((t, i) => { if (t && t.ms <= ms) { timers[i] = null; t.fn(); } }),
    key: (k, init) => env.document.activeElement.dispatchEvent(new env.window.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, ...init })),
    fire: (n) => env.document.dispatchEvent(new env.window.Event(n)),
    click: (id) => $(id).dispatchEvent(new env.window.MouseEvent('click', { bubbles: true, cancelable: true })),
  };
}

test('the mouse at the left edge opens it, at any height', () => {
  for (const y of [5, 500, 799]) {
    const p = boot();
    p.move(2, y);
    assert.ok(!p.open(), 'not while only passing');
    p.wait(120);
    assert.ok(p.open(), `open at y=${y}`);
    assert.strictEqual(p.$('menu-btn').getAttribute('aria-expanded'), 'true');
  }
});

test('going for a row\'s ‹ does not open it', () => {
  const p = boot();
  for (const x of [24, 30, 59]) p.move(x, 270); // all across the button
  p.wait(1000);
  assert.ok(!p.open(), 'the pointer on ‹');
  p.move(2, 270); // overshot it to the edge
  p.wait(120);
  assert.ok(!p.open(), 'an overshoot has time to come back');
  p.move(30, 270);
  p.wait(1000);
  assert.ok(!p.open(), 'and coming back calls it off');
  p.move(2, 270); // resting there is asking
  p.wait(450);
  assert.ok(p.open(), 'staying at the edge beside a ‹ still opens it');
});

test('a drag or an open dialog keeps the edge quiet', () => {
  const p = boot();
  p.move(2, 5, { buttons: 1 });
  p.wait(1000);
  assert.ok(!p.open(), 'dragging');
  const d = p.doc.createElement('div');
  d.setAttribute('data-couch-overlay', '');
  p.doc.body.appendChild(d);
  p.move(2, 5);
  p.wait(1000);
  assert.ok(!p.open(), 'a dialog is up');
});

test('the mouse leaving the drawer closes it, and the ring never moved', () => {
  const p = boot();
  p.$('c2').focus();
  p.move(2, 5); p.wait(120);
  p.move(600, 300); p.move(200, 300); p.wait(250);
  assert.ok(p.open(), 'back inside in time');
  p.move(600, 300); p.wait(250);
  assert.ok(!p.open());
  p.wait(180);
  assert.ok(p.$('menu-drawer').hidden, 'gone from the page after the slide');
  assert.strictEqual(p.ring(), 'c2');
});

test('Left at the start of a row opens it; Right or Back closes it where the ring was', () => {
  for (const out of ['ArrowRight', 'Escape']) {
    const p = boot();
    p.$('c2').focus();
    p.key('ArrowLeft');
    assert.strictEqual(p.ring(), 'c1', 'first along the row');
    assert.ok(!p.open());
    p.key('ArrowLeft', { repeat: true });
    assert.ok(!p.open(), 'a held key stops at the start');
    p.key('ArrowLeft');
    assert.ok(p.open());
    assert.strictEqual(p.ring(), 'music');
    p.key('ArrowDown');
    assert.strictEqual(p.ring(), 'tv', 'the ring walks the drawer');
    p.move(900, 300); p.wait(1000);
    assert.ok(p.open(), 'a bumped mouse that was never in it does not close it');
    p.key(out);
    assert.ok(!p.open(), out);
    assert.strictEqual(p.ring(), 'c1');
  }
});

test('Menu opens it; the shade closes it; leaving the page or the search does too', () => {
  const p = boot();
  p.$('menu-btn').focus();
  p.click('menu-btn');
  assert.ok(p.open());
  assert.strictEqual(p.ring(), 'music');
  p.click('shade');
  assert.ok(!p.open());
  assert.strictEqual(p.ring(), 'menu-btn');
  for (const ev of ['turbo:before-cache', 'turbo:before-render']) {
    p.click('menu-btn');
    p.fire(ev);
    assert.ok(p.$('menu-drawer').hidden, ev + ' leaves no open copy');
  }
  p.click('menu-btn');
  p.$('search').focus();
  assert.ok(p.$('menu-drawer').hidden);
  assert.strictEqual(p.ring(), 'search', 'the search keeps the focus');
});

// ---- Other pages: grids that page, and the picture viewer -------------------
function bootPage(file, main, url, boxes) {
  const drawer = PAGE.slice(PAGE.indexOf('<div id="menu-drawer"'), PAGE.indexOf('<a id="c1"'));
  const env = loadController('couch.js', { html: `<!DOCTYPE html><html><body><main>${main}</main>${drawer}</body></html>`, url, stubs: { fetch: async () => ({ ok: true, text: async () => '<a class="band-album-card" id="p">p</a>' }) } });
  const all = { ...BOXES, ...boxes };
  const proto = env.window.HTMLElement.prototype;
  Object.defineProperty(proto, 'offsetParent', { configurable: true, get() { return this.closest('[hidden]') ? null : this.ownerDocument.body; } });
  proto.getBoundingClientRect = function () {
    const [x, y, w, h] = (!this.closest('[hidden]') && all[this.id]) || [0, 0, 0, 0];
    return { left: x, top: y, right: x + w, bottom: y + h, width: w, height: h };
  };
  proto.scrollIntoView = () => {};
  for (const f of ['menu_drawer.js', file]) env.window.eval(fs.readFileSync(path.join(__dirname, '../../web/static/' + f), 'utf8'));
  env.document.dispatchEvent(new env.window.Event('turbo:load'));
  const $ = (id) => env.document.getElementById(id);
  return { $, doc: env.document, open: () => $('menu-drawer').classList.contains('is-open'),
    press: (id, k, init) => { $(id).focus(); $(id).dispatchEvent(new env.window.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, ...init })); } };
}
const GRID = (page, total) => `<a id="far" href="/x">above and further left</a>
<div class="band-albums-grid" data-grid-pager data-page="${page}" data-total-pages="${total}">
<a id="g1" class="band-album-card" href="/1">1</a><a id="g2" class="band-album-card" href="/2">2</a></div>`;
const GBOX = { far: [0, 100, 20, 20], g1: [100, 300, 100, 100], g2: [220, 300, 100, 100] };
const tick = () => new Promise((r) => setTimeout(r, 5));

test('in a grid, Left from the first column opens it; page 2 goes back a page first', async () => {
  for (const total of [1, 3]) {
    const p = bootPage('grid_pager.js', GRID(1, total), 'http://localhost/tv', GBOX);
    p.press('g2', 'ArrowLeft');
    assert.ok(!p.open(), 'second column: just a step');
    assert.strictEqual(p.doc.activeElement.id, 'g1');
    p.press('g1', 'ArrowLeft', { repeat: true });
    assert.ok(!p.open(), 'held');
    assert.strictEqual(p.doc.activeElement.id, 'g1', 'a held key stays put');
    p.press('g1', 'ArrowLeft');
    assert.ok(p.open(), `${total} page(s)`);
    assert.strictEqual(p.doc.activeElement.id, 'music');
  }
  const p = bootPage('grid_pager.js', GRID(2, 3), 'http://localhost/tv', GBOX);
  p.press('g1', 'ArrowLeft');
  await tick();
  assert.ok(!p.open(), 'page 2 pages back');
  assert.strictEqual(p.doc.querySelector('.band-albums-grid').dataset.page, '1');
});

test('in the picture viewer, Left goes to the previous picture, and opens it at the first', () => {
  const view = (prev) => `<div class="photo-view" id="photoView" tabindex="0" data-prev="${prev}" data-next="/n"><div class="photo-view-actions"></div></div>`;
  const box = { photoView: [100, 100, 500, 400] };
  let p = bootPage('photo_view.js', view(''), 'http://localhost/photos/view?id=1', box);
  p.press('photoView', 'ArrowRight', { repeat: true });
  assert.ok(!p.open());
  p.press('photoView', 'ArrowLeft');
  assert.ok(p.open());
  p = bootPage('photo_view.js', view('/prev'), 'http://localhost/photos/view?id=2', box);
  p.press('photoView', 'ArrowLeft');
  assert.ok(!p.open(), 'there is a previous picture');
});

test('Left inside an open dialog stays in the dialog', () => {
  const p = bootPage('photo_view.js', '<div id="dlg" data-couch-overlay><button id="ok" data-couch-dismiss>OK</button></div>', 'http://localhost/tv', { dlg: [0, 0, 400, 300], ok: [50, 50, 80, 30] });
  p.press('ok', 'ArrowLeft');
  assert.ok(!p.open());
  assert.strictEqual(p.doc.activeElement.id, 'ok');
});
