'use strict';
// install.sh against a stand-in for the TV's installer, which answers 200 even
// when it refuses the app.
const { test } = require('node:test');
const assert = require('node:assert');
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');

const script = path.join(__dirname, '..', 'install.sh');
const zip = path.join(__dirname, '..', '..', 'dist', 'hespera-roku.zip');

function run(env) {
  return new Promise((resolve) => {
    const p = spawn('bash', [script], { env: { ...process.env, ...env } });
    let out = '';
    p.stdout.on('data', (d) => { out += d; });
    p.stderr.on('data', (d) => { out += d; });
    p.on('close', (code) => resolve({ code, out }));
  });
}

async function installAgainst(status, page) {
  const seen = { posts: 0 };
  const tv = http.createServer((req, res) => {
    const parts = [];
    req.on('data', (d) => parts.push(d));
    req.on('end', () => {
      if (!req.headers.authorization) {
        res.writeHead(401, { 'WWW-Authenticate': 'Digest qop="auth", realm="rokudev", nonce="1"' });
        res.end();
        return;
      }
      seen.posts += 1;
      seen.auth = req.headers.authorization;
      seen.body = Buffer.concat(parts);
      res.writeHead(status);
      res.end(page);
    });
  });
  await new Promise((r) => tv.listen(0, '127.0.0.1', r));
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'roku-install-'));
  const env = path.join(dir, 'roku.env');
  fs.writeFileSync(env, `ROKU_HOST=127.0.0.1:${tv.address().port}\nROKU_PASSWORD='a"b\\c'\nHESPERA_SERVER=http://10.0.0.9:8080\n`);
  try {
    return { ...(await run({ HESPERA_ROKU_ENV: env })), seen };
  } finally {
    tv.close();
    fs.rmSync(dir, { recursive: true });
  }
}

test('a success is a success, and the zip is what the TV needs', async () => {
  const r = await installAgainst(200, '<html>Install Success.</html>');
  assert.equal(r.code, 0, r.out);
  assert.equal(r.seen.posts, 1);
  assert.match(r.seen.auth, /username="rokudev"/);
  assert.match(r.seen.body.toString('latin1'), /name="mysubmit"\r\n\r\nInstall/);
  const names = execFileSync('unzip', ['-Z1', zip], { encoding: 'utf8' }).split('\n');
  for (const want of ['manifest', 'server.txt', 'source/main.brs', 'components/MainScene.xml', 'images/icon_hd.png', 'images/ring.9.png', 'fonts/NotoSans-Bold.ttf', 'fonts/OFL.txt']) {
    assert.ok(names.includes(want), want + ' is missing from the top of the zip');
  }
  assert.ok(!names.some((n) => /test|node_modules|package/.test(n)), 'development files in the zip');
  assert.equal(execFileSync('unzip', ['-p', zip, 'server.txt'], { encoding: 'utf8' }), 'http://10.0.0.9:8080');
});

test('a refusal sent with 200 fails', async () => {
  const r = await installAgainst(200, '<html>Install Failure: Compilation Failed.</html>');
  assert.notEqual(r.code, 0);
  assert.match(r.out, /Compilation Failed/);
});

test('an answer it does not know fails', async () => {
  const r = await installAgainst(200, '<html>Something new</html>');
  assert.notEqual(r.code, 0);
  assert.match(r.out, /Something new/);
});

test('a wrong password says so', async () => {
  const r = await installAgainst(401, '');
  assert.notEqual(r.code, 0);
  assert.match(r.out, /refused the password/);
});

test('no TV there says so', async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'roku-install-'));
  const env = path.join(dir, 'roku.env');
  fs.writeFileSync(env, 'ROKU_HOST=127.0.0.1:1\nROKU_PASSWORD=x\n');
  const r = await run({ HESPERA_ROKU_ENV: env });
  fs.rmSync(dir, { recursive: true });
  assert.notEqual(r.code, 0);
  assert.match(r.out, /couldn't reach/);
});
