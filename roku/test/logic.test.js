'use strict';
// Runs logic_test.brs in the brs interpreter, over the app's own source/logic.brs and
// source/pages.brs, tvpages.brs and video.brs.
const { test } = require('node:test');
const assert = require('node:assert');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

test('the app logic, against the server sample answers', () => {
  const root = path.join(__dirname, '..');
  const out = execFileSync(path.join(root, 'node_modules/.bin/brs'), ['source/logic.brs', 'source/pages.brs', 'source/tvpages.brs', 'source/video.brs', 'test/logic_test.brs', 'test/tv_test.brs'],
    { cwd: root, encoding: 'utf8', timeout: 60000 });
  const checks = /^checks (\d+)$/m.exec(out);
  assert.ok(checks, 'the run stopped early:\n' + out);
  assert.ok(Number(checks[1]) > 200, 'only ' + checks[1] + ' checks ran');
  assert.doesNotMatch(out, /FAIL/, out);
  const icons = new Set([...out.matchAll(/^icon (\S+)$/gm)].map((m) => m[1]));
  assert.ok(icons.size > 20, 'only ' + icons.size + ' icons');
  // A missing picture is only an empty space on the TV.
  for (const n of icons) assert.ok(fs.existsSync(path.join(root, 'images', n + '.png')), 'no image for ' + n);
  const drawn = fs.readFileSync(path.join(root, 'source/draw.brs'), 'utf8');
  const shapes = [...drawn.matchAll(/AddShape\([^,]+, "(\w+)"/g)].map((m) => m[1]);
  assert.ok(shapes.length > 15);
  for (const n of shapes) assert.ok(fs.existsSync(path.join(root, 'images', n + '.9.png')), 'no shape ' + n);
});

test('focus is asked about before anything that may hold it is removed', () => {
  const dir = path.join(__dirname, '..', 'components');
  let asked = 0;
  for (const f of fs.readdirSync(dir).filter((n) => n.endsWith('.brs'))) {
    for (const body of fs.readFileSync(path.join(dir, f), 'utf8').split(/^end (?:sub|function)$/m)) {
      const at = body.indexOf('isInFocusChain()');
      if (at < 0) continue;
      asked++;
      assert.doesNotMatch(body.slice(0, at), /\.removeChild/, f + ': the focus is gone with the removed node');
    }
  }
  assert.ok(asked > 0);
});

test('a song change marks the open list, it never opens it anew', () => {
  const src = fs.readFileSync(path.join(__dirname, '..', 'components', 'NowPlayingView.brs'), 'utf8');
  const onTrack = /^sub onTrack\(\)$([\s\S]*?)^end sub$/m.exec(src)[1];
  assert.match(onTrack, /callFunc\("renew"/);
  assert.doesNotMatch(onTrack, /openQueue|openPanel/, 'the ring would jump back to the song playing');
});

// The order of things in VideoView.brs and MainScene.brs that no interpreter here can run.
const component = (name) => fs.readFileSync(path.join(__dirname, '..', 'components', name + '.brs'), 'utf8');
const body = (src, name) => {
  const m = new RegExp(`^(?:sub|function) ${name}\\([^\\n]*$([\\s\\S]*?)^end (?:sub|function)$`, 'm').exec(src);
  assert.ok(m, 'no ' + name);
  return m[1];
};
const before = (text, a, b, why) => {
  assert.ok(text.includes(a), 'no ' + a);
  assert.ok(text.includes(b), 'no ' + b);
  assert.ok(text.indexOf(a) < text.indexOf(b), why);
};

test('the music stops before a show starts, and a show saves its place before it goes', () => {
  const main = component('MainScene');
  before(body(main, 'watch'), 'm.player.command = "stop"', 'view.data = data', 'both would play');
  before(body(main, 'watch'), 'm.player.command = "stop"', 'topPage().data = data', 'both would play');
  before(body(main, 'pop'), 'callFunc("leave")', 'm.pages.removeChild', 'the place is lost with the view');
  before(body(component('VideoView'), 'leave'), 'save()', 'm.playing = false', 'nothing is saved once it has stopped');
});

test('a file that fails is retried converted once, then says so', () => {
  const failed = body(component('VideoView'), 'failed');
  before(failed, 'RetryMode(m.retried)', 'cantPlay(', 'never a black screen');
  before(failed, 'm.retried = true', 'askSession()', 'it would retry for ever');
});

test('the remote still works after a drawer over the picture closes', () => {
  const close = body(component('VideoView'), 'closePanel');
  before(close, 'm.controls.callFunc("takeFocus")', 'removeChildrenIndex', 'the focus goes with the drawer');
  // Every key but Back stays in the player, or it would start the music.
  const keys = body(component('VideoView'), 'onKeyEvent');
  assert.match(keys.trimEnd(), /return true$/);
});

test('every button the player draws does something', () => {
  const src = fs.readFileSync(path.join(__dirname, '..', 'source/tvpages.brs'), 'utf8');
  const handled = new Set([...body(component('VideoView'), 'press').matchAll(/what = "(\w+)"/g)].map((m) => m[1]));
  const drawn = [...src.matchAll(/"video:(\w+)"/g)].map((m) => m[1]);
  assert.ok(drawn.length > 12);
  for (const a of drawn) assert.ok(handled.has(a), 'nothing handles video:' + a);
});
