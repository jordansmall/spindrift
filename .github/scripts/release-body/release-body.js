'use strict';
// Checks a release PR body with release-please's own parser (pinned in
// package.json to the version googleapis/release-please-action bundles), not a
// reimplementation, so the check cannot drift from what release time does.
const fs = require('node:fs');
const { FilePullRequestOverflowHandler } = require('release-please/build/src/util/pull-request-overflow-handler.js');
const { PullRequestBody } = require('release-please/build/src/util/pull-request-body.js');

const quiet = { error() {}, warn() {}, info() {}, debug() {}, trace() {} };
const parse = (body) => PullRequestBody.parse(body, quiet);

// Any <letter...> token (<name>, <ns:name>, <the name>, <name x="1">) makes
// node-html-parser swallow every later <details>. Entities do not survive
// release-please's double parse; {name} does and reads as text.
function rewrite(body) {
  return body.replace(/<(\/?)([A-Za-z][^<>\n]*)>/g, (tag, slash, name) =>
    /^(details|summary)$/i.test(name) ? tag : `{${slash}${name}}`);
}

const key = (component, version) => `${component || ''}@${version}`;
// An undefined parse has no release sections (an overflow stub, say).
const entries = (parsed) => (parsed?.releaseData ?? []).map((r) => key(r.component, r.version)).sort();

// Past 65536 chars release-please swaps the body for a link and keeps the notes
// on a branch; asking its own handler where it would fetch them avoids a regex.
async function notesBranch(body) {
  let branch = null;
  const github = { getFileContentsOnBranch: async (_path, b) => {
    branch = b;
    return { parsedContent: '' };
  } };
  await new FilePullRequestOverflowHandler(github, quiet).parseOverflow({ body });
  return branch;
}

// release-please parses the merged body, serializes it, and the strategy
// parses that string again; a section lost on either pass is lost for good.
function releasedComponents(body) {
  const once = parse(body);
  return entries(once && parse(once.toString()));
}

function bumpedComponents(config, base, head) {
  return Object.keys(head)
    .filter((p) => head[p] !== base[p])
    .map((p) => key(config.packages[p]?.component, head[p]))
    .sort();
}

async function main([cmd, ...args]) {
  if (cmd === 'rewrite' && args.length === 1) {
    process.stdout.write(rewrite(fs.readFileSync(args[0], 'utf8')));
    return 0;
  }
  if (cmd === 'notes-branch' && args.length === 1) {
    const branch = await notesBranch(fs.readFileSync(args[0], 'utf8'));
    if (branch) process.stdout.write(`${branch}\n`);
    return 0;
  }
  if (cmd === 'check' && args.length === 4) {
    const [body, config, base, head] = args;
    const read = (f) => fs.readFileSync(f, 'utf8');
    const want = bumpedComponents(JSON.parse(read(config)), JSON.parse(read(base)), JSON.parse(read(head)));
    const got = releasedComponents(read(body));
    const missing = want.filter((e) => !got.includes(e));
    const unexpected = got.filter((e) => !want.includes(e));
    for (const e of missing) console.error(`missing: ${e}`);
    for (const e of unexpected) console.error(`unexpected: ${e}`);
    return missing.length || unexpected.length ? 1 : 0;
  }
  console.error('usage: release-body.js rewrite <body> | notes-branch <body> | check <body> <config> <base-manifest> <head-manifest>');
  return 2;
}

module.exports = { rewrite, releasedComponents, bumpedComponents };
if (require.main === module) main(process.argv.slice(2)).then((code) => { process.exitCode = code; });
