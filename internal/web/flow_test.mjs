// Tests of what travels the architecture page's diagram: node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Flow, GAP, HOLD, Headline, QUEUE, QUIET, ROUTES, HEIGHT_FLOOR, fitDiagram, fitScale, kindOf, quietNews, waitingText, youNote } from './static/flow.js';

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
  assert.equal(flow.state(4000, 'lost'), 'lost');
  assert.equal(flow.state(4000, 'dozing'), 'dozing', 'a stream closed because nobody was looking is not a lost recorder');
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

test('in a laptop window the diagram shrinks by height too, so the news under it can be seen', () => {
  // 1366x650: a diagram 1322 wide and 568 tall, with 470 px left for it once the
  // header and the news have theirs. It used to stay full size and push the news off.
  const laptop = fitDiagram({ roomW: 1322, roomH: 470, width: 1322, height: 568 });
  assert.ok(laptop.scale < 1 && 568 * laptop.scale <= 470, `scale ${laptop.scale}`);
  // Shrunk towards its left edge, it is moved back to the middle.
  assert.equal(laptop.dx, Math.round((1322 - 1322 * laptop.scale) / 2));
  assert.equal(laptop.scrolls, false);

  const roomy = fitDiagram({ roomW: 1880, roomH: 900, width: 1500, height: 540 });
  assert.deepEqual(roomy, { scale: 1, dx: 0, scrolls: false }, 'a big window: as it was');

  // Narrow and short: whichever needs it smaller wins, and it is centred in the room.
  const small = fitDiagram({ roomW: 956, roomH: 480, width: 1100, height: 600 });
  assert.equal(small.scale, 0.8);
  assert.equal(small.dx, Math.round((956 - 1100 * 0.8) / 2));
  assert.equal(small.scrolls, false, 'shrunk to fit: nothing to scroll sideways to');

  // A very short window doesn't shrink it past reading; the page scrolls instead.
  assert.equal(fitDiagram({ roomW: 1322, roomH: 200, width: 1322, height: 568 }).scale, HEIGHT_FLOOR);
  // A phone still scrolls sideways below half size.
  assert.equal(fitDiagram({ roomW: 400, roomH: 900, width: 1100, height: 600 }).scrolls, true);
  assert.deepEqual(fitDiagram({ roomW: 0, roomH: 0, width: 1100, height: 600 }), { scale: 1, dx: 0, scrolls: false }, 'not laid out yet');
});

test("the visitor's own change keeps the news until it has arrived, and townsfolk chatter waits", () => {
  const head = new Headline();
  const folk = (id) => ({ id, kind: 'townsfolk' });
  assert.equal(head.offer(folk(1), 0), true, 'with nothing told yet, anything is news');
  assert.equal(head.offer(folk(2), 100), true, 'townsfolk news follows townsfolk news');
  const mine = { id: 3, kind: 'hand' };
  assert.equal(head.offer(mine, 200), true, 'a psql change takes the news at once');
  assert.equal(head.offer(folk(4), 900), false, 'not while it is still on its way');
  head.arrived(folk(2), 1000);
  assert.equal(head.offer(folk(5), 4000), false, 'another dot arriving changes nothing');
  head.arrived(mine, 5000);
  assert.equal(head.offer(folk(6), 5000 + HOLD - 1), false, 'it stays a moment after it has arrived');
  assert.equal(head.offer(folk(7), 5000 + HOLD), true, 'then the townsfolk have the news again');
  const undo = { id: 8, kind: 'undo' };
  assert.equal(head.offer(undo, 9000), true, 'Undo takes the news from the townsfolk');
  assert.equal(head.offer({ id: 9, kind: 'back' }, 9500), true, "the visitor's own news can follow their own news");
  assert.equal(head.offer(folk(10), 9500 + 60_000), true, 'a dot that never arrives lets go in the end');
});

// Found in public mode: after the recorder's "bye" (nobody had touched the page for
// STREAM_IDLE) the header said "Dozing", but the news under the diagram said in red
// that the recorder was lost, until the mouse moved.
test('a dozing page says it is dozing, not that the recorder is lost', () => {
  const flow = new Flow();
  flow.record(change(1, { townsfolk: true }), 1000); // a dot still on its way when the bye comes
  assert.equal(flow.state(1000, 'dozing'), 'dozing');
  const [first, then] = quietNews('dozing');
  assert.match(first, /^Dozing\./);
  assert.match(then, /Move the mouse/);
  for (const words of [first, then]) assert.doesNotMatch(words, /Lost|lost|running\?/);
  assert.match(quietNews('lost')[0], /Lost the recorder/);
  assert.deepEqual(quietNews('waiting', { quietFor: 12_000, paused: true }), waitingText(12_000, true));
});

test('in public mode the architecture page offers no psql', async () => {
  for (const paused of [true, false]) {
    assert.doesNotMatch(waitingText(5000, paused, true)[1], /psql/);
    assert.match(waitingText(5000, paused, false)[1], /psql/, 'locally psql is still offered');
    assert.doesNotMatch(quietNews('waiting', { quietFor: 5000, paused, open: true }).join(' '), /psql/);
  }
  assert.match(waitingText(5000, true, true)[1], /paused/);
  assert.doesNotMatch(youNote(true), /psql/);
  assert.match(youNote(true), /disaster buttons/);
  // The page as served says what youNote says locally, so nothing changes without public mode.
  const { readFile } = await import('node:fs/promises');
  const html = await readFile(new URL('./static/architecture.html', import.meta.url), 'utf8');
  assert.ok(html.includes(`<p class="note">${youNote(false)}</p>`), 'the You sign in architecture.html matches youNote(false)');
});
