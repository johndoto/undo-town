// Tests that the README's clips and pictures are there: node --test tools/docs_test.mjs
// Every file in docs/ the README links to must exist, every file in docs/ must be used,
// and both pages (the town and "how it works") must have a clip, not only a picture.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync } from 'node:fs';

const root = new URL('../', import.meta.url);
const readme = readFileSync(new URL('README.md', root), 'utf8');
const linked = [...readme.matchAll(/\]\((docs\/[^)\s]+)\)/g)].map((m) => m[1]);
const section = (title) => {
  const start = readme.indexOf(`\n${title}\n`);
  assert.notEqual(start, -1, `the README has no "${title}" section`);
  const next = readme.slice(start + title.length + 2).search(/\n#{1,3} /);
  return readme.slice(start, next === -1 ? undefined : start + title.length + 2 + next);
};

test('every clip and picture the README links to is in docs', () => {
  assert.ok(linked.length > 0);
  for (const path of linked) assert.ok(existsSync(new URL(path, root)), `${path} is missing`);
});

test('every file in docs is used by the README', () => {
  for (const name of readdirSync(new URL('docs/', root))) {
    assert.ok(linked.includes(`docs/${name}`), `docs/${name} isn't in the README`);
  }
});

test('the town and the architecture page each have a clip and its MP4', () => {
  const top = readme.slice(0, readme.indexOf('\n## '));
  assert.match(top, /\]\(docs\/undo\.gif\)/);
  assert.match(top, /\]\(docs\/undo\.mp4\)/);
  const how = section('### See how it works');
  assert.match(how, /\]\(docs\/flow\.gif\)/, '"See how it works" has no clip');
  assert.match(how, /\]\(docs\/flow\.mp4\)/);
  assert.match(how, /\]\(docs\/architecture\.png\)/);
});
