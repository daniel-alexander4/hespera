'use strict';
// start_param.js — the one-shot ?begin=1 / ?end=1.
const test = require('node:test');
const assert = require('node:assert');
const { loadController } = require('./harness');

const load = (url) => loadController('start_param.js', { html: '<!DOCTYPE html><body></body>', url }).window;

test('drops begin and end, keeps the rest of the address and Turbo\'s history state', () => {
  for (const p of ['begin', 'end']) {
    const w = load(`http://localhost/book/reader?id=8&${p}=1&x=2#h`);
    w.history.replaceState({ turbo: { restorationIdentifier: 'abc' } }, '');
    w.hesperaStartParam()();
    assert.strictEqual(w.location.href, 'http://localhost/book/reader?id=8&x=2#h');
    assert.deepStrictEqual(JSON.parse(JSON.stringify(w.history.state)), { turbo: { restorationIdentifier: 'abc' } });
  }
});

test('never edits another page\'s address (Turbo has moved on by before-render)', () => {
  const w = load('http://localhost/book/reader?id=7&begin=1');
  const drop = w.hesperaStartParam();
  w.history.pushState({}, '', '/book/reader?id=8&begin=1');
  drop();
  assert.strictEqual(w.location.search, '?id=8&begin=1');
});
