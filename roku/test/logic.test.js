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
  // The same presets as the full app's.
  const web = /const EQ_PRESETS = (\{[\s\S]*?\n  \});/.exec(fs.readFileSync(path.join(root, '../web/static/player.js'), 'utf8'));
  const presets = Object.fromEntries([...out.matchAll(/^preset (.+?)=(\S+)$/gm)].map((m) => [m[1], m[2].split(',').map(Number)]));
  assert.deepStrictEqual(presets, new Function('return ' + web[1])());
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
  assert.match(onTrack, /callFunc\("remark"/);
  assert.doesNotMatch(onTrack, /openQueue|openPanel/, 'the ring would jump back to the song playing');
  assert.doesNotMatch(onTrack, /QueuePage|DrawItem|\.tracks/, 'the TV stops the app after 3 seconds here: 500 rows, a cover and the whole queue stay out of it');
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

test('skipping through songs opens only the one it stops on', () => {
  const player = component('Player');
  const command = body(player, 'onCommand');
  assert.match(command, /startTrack\(m\.top\.index \+ 1, true\)/);
  assert.match(command, /startTrack\(m\.top\.index - 1, true\)/);
  // A song that ends, or won't play, is followed at once.
  for (const n of ['onState', 'failed']) assert.match(body(player, n), /startTrack\(m\.top\.index \+ 1\)/);
  const start = body(player, 'startTrack');
  before(start, 'm.settling = false', 'openTrack()', 'an older pick would still be waiting');
  assert.doesNotMatch(start, /m\.audio\.(content|control) = "?(content|play)/, 'only openTrack asks for a song');
  for (const n of ['onState', 'onPosition', 'onDuration']) assert.match(body(player, n), /m\.settling\b/, n + ' would report the song before as this one');
});

test('no component watches a field that holds a node', () => {
  // A TV calls such an onChange for every change inside the node. The simulator does not, so only this sees it.
  const dir = path.join(__dirname, '..', 'components');
  let nodes = 0;
  for (const file of fs.readdirSync(dir).filter((f) => f.endsWith('.xml'))) {
    for (const field of fs.readFileSync(path.join(dir, file), 'utf8').match(/<field\b[^>]*type="node"[^>]*>/g) || []) {
      nodes++;
      assert.doesNotMatch(field, /onChange/, file);
    }
  }
  assert.ok(nodes > 0, 'found no node field: the search is broken');
  before(body(component('MainScene'), 'openPlayer'), 'page.player = m.player', 'page.callFunc("follow")', 'the page would show nothing');
});

test('the buttons leave while a song or a show plays', () => {
  const music = component('NowPlayingView');
  const video = component('VideoView');
  // The TV does not always say "playing": hiding may only wait for what is surely not playing.
  assert.doesNotMatch(body(music, 'doze'), /"playing"|"buffering"/);
  assert.match(body(music, 'doze'), /status = "paused" or status = "stopped"/);
  assert.doesNotMatch(body(video, 'doze'), /m\.status/);
  assert.match(body(video, 'doze'), /m\.paused/);
  // The next song, or the end of a wait, must not bring them back.
  assert.match(body(music, 'onStatus'), /if icon = "play" or not m\.controls\.asleep then wake\(\)/);
  assert.match(body(video, 'onState'), /if state <> "playing" or not m\.controls\.asleep then wake\(\)/);
  before(body(component('Player'), 'onPosition'), 'stepped <= 3', 'm.top.status = "playing"', 'the last song\'s place would count');
  // Hidden, they are not redrawn every second; back, they show the time at once.
  before(body(music, 'wake'), 'asleep = false', 'onTime()', 'the old time would show');
  before(body(video, 'wake'), 'asleep = false', 'showTime(m.shown)', 'the old time would show');
});

test('reports share one thread, and none is lost before it listens', () => {
  const main = component('MainScene');
  assert.doesNotMatch(body(main, 'send'), /CreateObject/);
  before(body(main, 'init'), 'observeField("ready", "onReporter")', 'm.reporter.control = "run"', 'ready could be missed');
  before(body(component('Reporter'), 'Listen'), 'observeField("post", port)', 'm.top.ready = true', 'the first reports would be lost');
});

test('going home saves the place and draws no page on the way', () => {
  const home = body(component('MainScene'), 'toHome');
  before(home, 'callFunc("leave")', 'removeChild', 'the place is lost with the view');
  assert.ok(home.indexOf('lookAtTop()') > home.indexOf('end while'));
});

test('a file that fails is retried converted once, then says so', () => {
  const failed = body(component('VideoView'), 'failed');
  before(failed, 'RetryMode(m.retried)', 'cantPlay(', 'never a black screen');
  before(failed.slice(failed.indexOf('RetryMode')), 'm.retried = true', 'askSession()', 'it would retry for ever');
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

test('a song with the equalizer waits for its copy, and never fails for it', () => {
  const player = component('Player');
  const open = body(player, 'openTrack');
  before(open, 'm.copies[key] = true', 'prepare(track)', 'a copy that is there is opened');
  assert.doesNotMatch(open.slice(open.indexOf('m.settling = true')), /openFile/, 'opened before its copy is there');
  // Refused, or a copy that won't play: the song itself, at the same place.
  before(body(player, 'onCopy'), 'm.refused = key', 'openTrack()', 'it would ask for ever');
  const failed = body(player, 'failed');
  before(failed, 'openFile(track, "", m.top.position)', 'm.failures = m.failures + 1', 'the song would be skipped');
  before(failed, 'm.refused = copyKey(track)', 'openFile(', 'it would be switched back to the copy');
  // Back at its place, unheard until then.
  const file = body(player, 'openFile');
  before(file, 'm.audio.mute = true', 'm.audio.control = "play"', 'its beginning would be heard');
  for (const n of ['startTrack', 'finish', 'openFile']) assert.match(body(player, n), /landed\(\)/, n + ' could leave the sound off');
  before(body(player, 'onPosition'), 'land(now)', 'm.top.position = now', 'the clock would jump to 0');
});

test('lyrics that come late are not shown on another song', () => {
  const view = component('NowPlayingView');
  before(body(view, 'onLyrics'), 'answer.request.id <> m.asked', 'makeRoom(true)', 'the last song\'s words');
  assert.match(body(view, 'dropLyrics'), /m\.asked = m\.asked \+ 1/);
  before(body(view, 'onTrack'), 'dropLyrics()', 'm.later.control = "start"', 'the old words would stay');
  before(body(view, 'onTime'), 'sing(', 'm.controls.asleep then return', 'the words would stop when the buttons leave');
});

test('what the TV remembers is read back', () => {
  const main = fs.readFileSync(path.join(__dirname, '..', 'source/main.brs'), 'utf8');
  const read = /for each name in \[([^\]]+)\]/.exec(main)[1];
  const saved = new Set();
  for (const c of ['Player', 'VideoView']) for (const m of component(c).matchAll(/option = \{ name: "(\w+)"/g)) saved.add(m[1]);
  assert.deepStrictEqual([...saved].sort(), ['autoSkip', 'boost', 'musicEq', 'musicEqBands', 'muteAds']);
  for (const n of saved) assert.ok(read.includes('"' + n + '"'), n + ' is forgotten');
});

test('a boosted episode that fails is tried as it is before anything else', () => {
  const view = component('VideoView');
  const failed = body(view, 'failed');
  before(failed, 'm.plain = true', 'RetryMode(m.retried)', 'the boost would use up the one retry');
  assert.match(body(view, 'askSession'), /m\.boost and not m\.plain/);
  assert.match(body(view, 'press'), /m\.boost = m\.session\.boost <> true/);
});
