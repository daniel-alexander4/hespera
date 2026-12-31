'use strict';
// Runs logic_test.brs in the brs interpreter, over the app's own source/logic.brs.
const { test } = require('node:test');
const assert = require('node:assert');
const { execFileSync } = require('node:child_process');
const path = require('node:path');

test('the app logic, against the server sample answers', () => {
  const root = path.join(__dirname, '..');
  const out = execFileSync(path.join(root, 'node_modules/.bin/brs'), ['source/logic.brs', 'test/logic_test.brs'],
    { cwd: root, encoding: 'utf8', timeout: 60000 });
  const checks = /^checks (\d+)$/m.exec(out);
  assert.ok(checks, 'the run stopped early:\n' + out);
  assert.ok(Number(checks[1]) > 50, 'only ' + checks[1] + ' checks ran');
  assert.doesNotMatch(out, /FAIL/, out);
});
