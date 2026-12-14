// Tests of the undo bar, with just enough of a page around it to run without a
// browser: node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

let page = new EventTarget();
globalThis.addEventListener = (...args) => page.addEventListener(...args);
class Fake extends EventTarget {
  dataset = {};
  style = {};
  hidden = false;
  textContent = '';
  children = [];
  names = new Set();
  classList = { add: (n) => this.names.add(n), remove: (n) => this.names.delete(n) };
  append(...c) { this.children.push(...c); }
  get lastChild() { return this.children.at(-1); }
  getContext() { return new Proxy({}, { get: () => () => {}, set: () => true }); }
}
globalThis.document = { createElement: () => new Fake() };
const { NOTHING, Oops } = await import('./static/oops.js');
const { clockText } = await import('./static/timeline.js');

let bar, oops, asked, answer;
beforeEach(() => {
  page = new EventTarget();
  asked = [];
  answer = { ok: true, text: 'Put back 38 buildings' };
  globalThis.fetch = async (path) => {
    asked.push(path);
    return { ok: answer.ok, json: async () => answer, text: async () => answer.text };
  };
  bar = new Fake();
  bar.hidden = true;
  oops = new Oops(bar);
});

const change = (seq, text, more) => ({ seq, text, kind: 'change', total: 38, time: Date.now(), ...more });
const deleted = change(7, 'Deleted 38 buildings');
const again = change(8, 'Saved 38 buildings again, with no difference', { same: true });
const settle = () => new Promise((r) => setTimeout(r, 5));
const ctrlZ = () => page.dispatchEvent(Object.assign(new Event('keydown'), { key: 'z', ctrlKey: true }));
const shows = (text, more, button) => assert.deepEqual(
  { text: oops.text.textContent, more: oops.more.textContent, button: !oops.button.hidden && !oops.button.disabled, up: bar.names.has('in') },
  { text, more, button, up: true });

test('a change by hand is offered, and one click takes it back', async () => {
  oops.hear(deleted);
  shows('Deleted 38 buildings', '', true);
  oops.button.dispatchEvent(new Event('click'));
  await settle();
  assert.deepEqual(asked, ['/api/undo/7']);
  shows('Put back 38 buildings', '', false);
});

test('a disaster that finds nothing to ruin leaves the offer alone', async () => {
  oops.hear(deleted);
  oops.say(NOTHING); // a button hit 0 rows
  shows('Deleted 38 buildings', NOTHING, true);
  oops.hear(change(8, 'Emptied out 0 rows', { total: 0, same: true }));
  shows('Deleted 38 buildings', NOTHING, true);
  ctrlZ();
  await settle();
  assert.deepEqual(asked, ['/api/undo/7']);
});

test('an update without a difference leaves the offer alone', async () => {
  oops.hear(deleted);
  oops.hear(again);
  shows('Deleted 38 buildings', 'Saved 38 buildings again, with no difference.', true);
  ctrlZ();
  await settle();
  assert.deepEqual(asked, ['/api/undo/7']);
});

test('without an offer, what did nothing is said but not offered', () => {
  oops.hear(again);
  shows('Saved 38 buildings again, with no difference.', '', false);
  ctrlZ();
  assert.deepEqual(asked, []);
});

test('a real change does take over', () => {
  oops.hear(deleted);
  oops.hear(change(9, 'Painted 3 roofs pink'));
  shows('Painted 3 roofs pink', '', true);
  assert.equal(oops.seq, 9);
});

test('ordinary life goes by unnoticed', () => {
  oops.hear(deleted);
  oops.hear(change(8, 'Ada Moss is happy', { townsfolk: true }));
  shows('Deleted 38 buildings', '', true);
});

test('undoing something older from the list keeps the offer', async () => {
  oops.hear(deleted);
  answer.text = "Nothing to put back. It's all there already.";
  await oops.undo(3, 'Cut down an oak tree');
  shows('Deleted 38 buildings', "Nothing to put back. It's all there already.", true);
  answer = { ok: false, text: 'Somebody else is busy with those rows.' };
  await oops.undo(3, 'Cut down an oak tree');
  shows('Deleted 38 buildings', "That undo didn't work. Somebody else is busy with those rows.", true);
  assert.equal(oops.seq, 7);
});

test('an undo that failed can be tried again, also after a notice', async () => {
  answer = { ok: false, text: 'The database is away.' };
  await oops.undo(3, 'Cut down an oak tree');
  shows("That didn't work.", 'The database is away.', true);
  oops.say(NOTHING);
  shows('Cut down an oak tree', NOTHING, true);
  ctrlZ();
  await settle();
  assert.deepEqual(asked, ['/api/undo/3', '/api/undo/3']);
});

const restored = change(8, 'Put back 3 Fern Road', { restores: { seq: 5, time: 1 }, left: 'Its shop stayed away.' });
const from = `As it was at ${clockText(1)}. Its shop stayed away.`; // where a restore came from is said

test('a restore can be undone from the bar', async () => {
  answer = { ok: true, changed: true, text: 'Put back 3 Fern Road', left: 'Its shop stayed away.' };
  const asking = oops.repair('/api/restore/5?table=buildings&key=3');
  oops.hear(restored); // the stream is often quicker than the answer
  shows('Put back 3 Fern Road', from, true);
  await asking;
  shows('Put back 3 Fern Road', from, true);
  oops.button.dispatchEvent(new Event('click'));
  await settle();
  assert.deepEqual(asked, ['/api/restore/5?table=buildings&key=3', '/api/undo/8']);
});

test('if the answer comes first, the button follows with the stream', async () => {
  answer = { ok: true, changed: true, text: 'Put back 3 Fern Road', left: '' };
  await oops.repair('/api/restore/5?table=buildings&key=3');
  shows('Put back 3 Fern Road', '', false);
  oops.hear(restored);
  shows('Put back 3 Fern Road', from, true);
});

test('taking back one row of a change says nothing about a moment', () => {
  oops.hear(change(8, 'Put back 3 Fern Road', { restores: { seq: 5, time: 1, row: true } }));
  shows('Put back 3 Fern Road', '', true);
});

// Undo takes back the last thing done, so a restore takes over from an older offer,
// whichever comes first: the answer to the request or the record in the stream.
test('a restore takes over from an older offer, and Undo takes back the restore', async () => {
  oops.hear(change(6, 'Renamed 3 buildings'));
  answer = { ok: true, changed: true, text: 'Put back 3 Fern Road', left: 'Its shop stayed away.' };
  const asking = oops.repair('/api/restore/5?table=buildings&key=3');
  oops.hear(restored);
  shows('Put back 3 Fern Road', from, true);
  await asking;
  shows('Put back 3 Fern Road', from, true);
  oops.button.dispatchEvent(new Event('click'));
  await settle();
  assert.deepEqual(asked, ['/api/restore/5?table=buildings&key=3', '/api/undo/8']);
});

test('a restore takes over from the disaster also when the answer comes first', async () => {
  oops.hear(deleted);
  answer = { ok: true, changed: true, text: 'Put back 39 buildings', left: '' };
  await oops.repair('/api/restore/5?table=buildings');
  shows('Put back 39 buildings', '', false); // nothing to press until its record comes
  ctrlZ();
  assert.deepEqual(asked, ['/api/restore/5?table=buildings']);
  oops.hear(change(8, 'Put back 39 buildings', { restores: { seq: 5, time: 1 } }));
  shows('Put back 39 buildings', `As it was at ${clockText(1)}.`, true);
  ctrlZ();
  await settle();
  assert.equal(asked.at(-1), '/api/undo/8');
});

test('putting one row of the disaster back is the newest thing to undo', async () => {
  oops.hear(deleted);
  answer = { ok: true, changed: true, text: 'Put back 3 Fern Road', left: '' };
  await oops.repair('/api/undo/7?table=buildings&key=3');
  oops.hear(change(8, 'Put back 3 Fern Road', { restores: { seq: 7, time: 1, row: true } }));
  shows('Put back 3 Fern Road', '', true);
  ctrlZ();
  await settle();
  assert.equal(asked.at(-1), '/api/undo/8');
});

test('what cannot be put back is said plainly', async () => {
  answer = { ok: false, text: 'The table "trees" was dropped.' };
  await oops.repair('/api/restore/5?table=trees');
  shows("That didn't work.", 'The table "trees" was dropped.', false);
  answer = { ok: true, changed: false, text: 'Nothing could be put back.', left: 'Something newer has taken its place.' };
  await oops.repair('/api/restore/5?table=buildings&key=3');
  shows('Nothing could be put back.', 'Something newer has taken its place.', false);
  oops.hear(deleted);
  await oops.repair('/api/restore/5?table=buildings&key=3');
  shows('Deleted 38 buildings', 'Nothing could be put back. Something newer has taken its place.', true);
});

test('a page that just loaded looks past what made no difference', () => {
  oops.catchUp([change(9, 'Emptied out 0 rows', { total: 0, same: true }), again, deleted]);
  shows('Deleted 38 buildings', '', true);
});

test('a page that just loaded offers nothing that is old or already undone', () => {
  oops.catchUp([again, change(7, 'Deleted 38 buildings', { time: Date.now() - 60_000 })]);
  oops.catchUp([again, change(8, 'Put back 38 buildings', { undoes: 7 }), { ...deleted, undone: 'yes' }]);
  assert.equal(oops.seq, 0);
  assert.ok(bar.hidden);
});
