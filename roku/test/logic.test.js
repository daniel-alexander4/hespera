'use strict';
// Runs logic_test.brs in the brs interpreter, over the app's own source/logic.brs and
// source/pages.brs.
const { test } = require('node:test');
const assert = require('node:assert');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

test('the app logic, against the server sample answers', () => {
  const root = path.join(__dirname, '..');
  const out = execFileSync(path.join(root, 'node_modules/.bin/brs'), ['source/logic.brs', 'source/pages.brs', 'test/logic_test.brs'],
    { cwd: root, encoding: 'utf8', timeout: 60000 });
  const checks = /^checks (\d+)$/m.exec(out);
  assert.ok(checks, 'the run stopped early:\n' + out);
  assert.ok(Number(checks[1]) > 110, 'only ' + checks[1] + ' checks ran');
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
