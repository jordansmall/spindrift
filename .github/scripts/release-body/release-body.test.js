'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const rb = require('./release-body.js');

const td = (n) => path.join(__dirname, 'testdata', n);
const read = (n) => fs.readFileSync(td(n), 'utf8');
const json = (n) => JSON.parse(read(n));
// pr-8034-body.md is reconstructed from release commit 54e8b6684's CHANGELOG diffs.
const raw = read('pr-8034-body.md');
const bumped = rb.bumpedComponents(json('config.json'), json('base-manifest.json'), json('head-manifest.json'));

test('bumpedComponents lists each changed path, root as a bare version', () => {
  assert.deepStrictEqual(bumped, [
    '@0.38.0', 'claude@0.4.2', 'github@0.6.3', 'jira@0.5.1', 'opencode@0.4.0', 'pi@0.4.0',
  ]);
});

test('rewrite turns <name> into {name} and leaves details/summary alone', () => {
  const out = rb.rewrite(raw);
  assert.ok(out.includes('spindrift.connectors.{name}.shadow'));
  assert.ok(!out.includes('<name>'));
  assert.strictEqual(rb.rewrite('<details><summary>x</summary></details> </name> <Foo.bar-1>'),
    '<details><summary>x</summary></details> {/name} {Foo.bar-1}');
});

for (const tag of ['<ns:name>', '<the name>', '<name x="1">']) {
  test(`rewrite keeps pi parseable when the notes hold ${tag}`, () => {
    const body = raw.replaceAll('<name>', tag);
    assert.ok(!rb.releasedComponents(body).includes('pi@0.4.0'));
    assert.ok(rb.releasedComponents(rb.rewrite(body)).includes('pi@0.4.0'));
  });
}

test('bumpedComponents counts a component absent from the base manifest as bumped', () => {
  const config = { packages: { new: { component: 'new' } } };
  assert.deepStrictEqual(rb.bumpedComponents(config, {}, { new: '0.1.0' }), ['new@0.1.0']);
});

function cli(...args) {
  return spawnSync(process.execPath, [path.join(__dirname, 'release-body.js'), ...args], { encoding: 'utf8' });
}
const check = (body, head = td('head-manifest.json')) =>
  cli('check', body, td('config.json'), td('base-manifest.json'), head);
const mkTmpDir = () => fs.mkdtempSync(path.join(os.tmpdir(), 'rb-'));
const rewrittenBody = (dir) => {
  const body = path.join(dir, 'body.md');
  fs.writeFileSync(body, cli('rewrite', td('pr-8034-body.md')).stdout);
  return body;
};

test('check fails on the raw body naming pi, passes once rewritten', () => {
  const bad = check(td('pr-8034-body.md'));
  assert.strictEqual(bad.status, 1);
  assert.match(bad.stderr, /pi@0\.4\.0/);

  const ok = check(rewrittenBody(mkTmpDir()));
  assert.strictEqual(ok.status, 0, ok.stderr);
});

test('check fails when the body lists a component the manifest does not bump', () => {
  const dir = mkTmpDir();
  const body = rewrittenBody(dir);
  const head = path.join(dir, 'head-manifest.json');
  const unbumped = { ...json('head-manifest.json'), 'connectors/pi': json('base-manifest.json')['connectors/pi'] };
  fs.writeFileSync(head, JSON.stringify(unbumped));
  const bad = check(body, head);
  assert.strictEqual(bad.status, 1);
  assert.match(bad.stderr, /unexpected: pi@0\.4\.0/);
});

const branch = 'release-please--branches--main--release-notes';
const overflow = 'This release is too large to preview in the pull request body. View the full release notes here: '
  + `https://github.com/jordansmall/spindrift/blob/${branch}/release-notes.md`;
const overflowFile = () => {
  const f = path.join(mkTmpDir(), 'overflow.md');
  fs.writeFileSync(f, overflow);
  return f;
};

test('notes-branch prints the branch for an overflow body and nothing otherwise', () => {
  const yes = cli('notes-branch', overflowFile());
  assert.strictEqual(yes.status, 0, yes.stderr);
  assert.strictEqual(yes.stdout, `${branch}\n`);
  const no = cli('notes-branch', td('pr-8034-body.md'));
  assert.strictEqual(no.status, 0, no.stderr);
  assert.strictEqual(no.stdout, '');
});

test('check reports every bumped component missing on an overflow body', () => {
  const bad = check(overflowFile());
  assert.strictEqual(bad.status, 1);
  assert.doesNotMatch(bad.stderr, /TypeError/);
  for (const e of bumped) assert.ok(bad.stderr.includes(`missing: ${e}\n`), bad.stderr);
});
