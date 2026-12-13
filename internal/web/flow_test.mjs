// Tests of what travels the architecture page's diagram: node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Flow, GAP, QUEUE, QUIET, ROUTES, fitScale, kindOf, waitingText } from './static/flow.js';

const change = (seq, more = {}) => ({ seq, kind: 'change', text: `change ${seq}`, time: 0, total: 1, ...more });

// run hands out dots until time until, and lets each arrive after it takes, as the
// drawing would. It returns the dots in the order they set off, with their times.
function run(flow, from, until, takes = 2000) {
  const out = [];
  const moving = [];
  for (let now = from; now <= until; now += 50) {
    for (const d of flow.due(now)) {
      out.push({ ...d, left: now });
      moving.push({ d, done: now + takes });
    }
    for (const m of moving.filter((m) => m.done <= now)) {
      moving.splice(moving.indexOf(m), 1);
      flow.arrived(m.d, now);
    }
  }
  return out;
}

test('each kind of record takes its own road, and all of them end on the page', () => {
  assert.equal(kindOf(change(1, { townsfolk: true })), 'townsfolk');
  assert.equal(kindOf(change(2)), 'hand');
  assert.equal(kindOf(change(3, { undoes: 2 })), 'back');
  assert.equal(kindOf(change(4, { restores: { seq: 1 } })), 'back');
  assert.equal(kindOf({ seq: 5, kind: 'start' }), 'note');
  for (const k of ['townsfolk', 'hand', 'back', 'note']) {
    assert.deepEqual(ROUTES[k].slice(-5), ['postgres', 'feed', 'history', 'stream', 'page'], k);
  }
  assert.deepEqual(ROUTES.undo, ['page', 'undo', 'postgres'], 'an undo goes the other way');
});

test("an undo's record comes back only after the undo has reached Postgres", () => {
  const flow = new Flow();
  flow.signal({ kind: 'undo', seq: 7 }, 0);
  flow.record(change(8, { undoes: 7 }), 40); // Postgres was quicker than the drawing
  flow.signal({ kind: 'undo', seq: 7, done: true, changed: true, text: 'Put back 40 buildings' }, 60);
  const dots = run(flow, 0, 6000, 2000);
  assert.deepEqual(dots.map((d) => d.kind), ['undo', 'back']);
  assert.ok(dots[1].left >= dots[0].left + 2000, `came back at ${dots[1].left}, before the undo got there`);
  assert.equal(flow.outgoing.length, 0);
});

test('an undo that puts nothing back goes out, and nothing comes back', () => {
  const said = [];
  const flow = new Flow({ said: (stop, text) => said.push([stop, text]) });
  flow.signal({ kind: 'undo', seq: 7 }, 0);
  flow.signal({ kind: 'undo', seq: 7, done: true, changed: false, text: "Nothing to put back. It's all there already." }, 30);
  assert.deepEqual(run(flow, 0, 5000).map((d) => d.kind), ['undo']);
  assert.equal(flow.outgoing.length, 0);
  assert.deepEqual(said.at(-1), ['undo', "Nothing to put back. It's all there already."]);
  // A later change by somebody else isn't taken for the undo's record.
  flow.record(change(9), 5000);
  assert.deepEqual(run(flow, 5000, 6000).map((d) => d.kind), ['hand']);
});

test("an undo's record with no undo seen (the page opened late) comes straight from Postgres", () => {
  const flow = new Flow();
  flow.record(change(8, { undoes: 7 }), 0);
  assert.deepEqual(run(flow, 0, 100).map((d) => d.route[0]), ['postgres']);
});

test('dots on one road keep their distance, and a flood is counted, not drawn', () => {
  const flow = new Flow();
  for (let i = 1; i <= QUEUE + 4; i++) flow.record(change(i, { townsfolk: true }), 0);
  assert.equal(flow.skipped, 4);
  const dots = run(flow, 0, 10_000);
  assert.equal(dots.length, QUEUE);
  for (let i = 1; i < dots.length; i++) assert.ok(dots[i].left - dots[i - 1].left >= GAP);
  // Another road isn't held up.
  flow.record(change(99), 10_000);
  flow.record(change(100, { townsfolk: true }), 10_000);
  assert.deepEqual(run(flow, 10_000, 10_000).map((d) => d.kind).sort(), ['hand', 'townsfolk']);
});

test('dragging the slider sends one blue dot, not one for every moment', () => {
  const flow = new Flow();
  for (let t = 0; t < 600; t += 30) flow.signal({ kind: 'rewind', seq: 5, done: true, text: 'x' }, t);
  assert.deepEqual(run(flow, 0, 3000).map((d) => d.kind), ['rewind']);
});

test('the flow says when it is waiting, and only then', () => {
  const flow = new Flow();
  assert.equal(flow.state(0), 'waiting', 'nothing has happened since the page opened');
  flow.record(change(1, { townsfolk: true }), 1000);
  assert.equal(flow.state(1000), 'moving');
  run(flow, 1000, 4000, 2000); // it gets there at 3000
  assert.equal(flow.state(3000 + QUIET - 100), 'moving', 'it has only just got there');
  assert.equal(flow.state(3000 + QUIET + 100), 'waiting');
  assert.equal(flow.state(4000, false), 'lost');
  // While an undo is on its way, it isn't waiting, however long that takes.
  flow.signal({ kind: 'undo', seq: 1 }, 20_000);
  flow.due(20_000);
  assert.equal(flow.state(20_000 + QUIET * 2), 'moving');
});

test('the waiting words say why, and what to do', () => {
  const [first, then] = waitingText(12_000, true);
  assert.match(first, /^Waiting for changes\. Nothing has reached the history for 12 seconds\.$/);
  assert.match(then, /paused/);
  assert.match(waitingText(Infinity, false)[0], /since this page opened/);
  assert.match(waitingText(150_000, false)[0], /for 2 minutes/);
  assert.doesNotMatch(waitingText(5000, false)[1], /paused/);
});

test('the undo block tells how it went only once the dot has reached Postgres', () => {
  const said = [];
  const flow = new Flow({ said: (stop, text) => said.push([stop, text]) });
  flow.signal({ kind: 'undo', seq: 7 }, 0);
  flow.signal({ kind: 'undo', seq: 7, done: true, changed: true, text: 'Put back 40 buildings' }, 30);
  assert.deepEqual(said, [['undo', 'Taking back record 7']], 'the answer came before the dot got there');
  run(flow, 0, 3000, 2000);
  assert.deepEqual(said.at(-1), ['undo', 'Put back 40 buildings']);
});

test('the diagram shrinks to fit a narrow window instead of hiding Postgres off to the side', () => {
  assert.equal(fitScale(1300, 1100), 1, 'room enough: full size');
  assert.equal(fitScale(1100, 1100), 1);
  assert.equal(fitScale(880, 1100), 0.8, 'a little short: shrinks to fit exactly');
  assert.equal(fitScale(605, 1100), 0.55, 'a phone: still the whole diagram, to be zoomed by hand');
  assert.equal(fitScale(300, 1100), 0.5, 'never smaller than half; below that it scrolls');
  assert.equal(fitScale(0, 1100), 1, 'not laid out yet: leave it alone');
});
