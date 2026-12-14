// Tests of looking back, without a browser: node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

const { Rewind } = await import('./static/rewind.js');
const { agoText, Axis, pausedAt, unfold } = await import('./static/timeline.js');

const near = (got, want) => assert.ok(Math.abs(got - want) < 1e-6, `${got} should be ${want}`);

test('an axis without pauses is a straight line', () => {
  const axis = new Axis(1000, 2000);
  near(axis.x(1250), 0.25);
  near(axis.time(0.25), 1250);
  near(axis.x(0), 0); // beyond the ends it stops
  near(axis.x(9999), 1);
  near(axis.time(1), 2000);
});

test('a long pause is folded up, wherever it is', () => {
  const night = 12 * 3600_000;
  for (const pauses of [[[60_000, 60_000 + night]], [[0, night]], [[120_000, 120_000 + night]], [[0, night / 2], [night / 2 + 60_000, night + 60_000]]]) {
    const axis = new Axis(0, 120_000 + night, pauses);
    near(axis.x(0), 0);
    near(axis.x(axis.to), 1);
    let before = -1;
    for (let i = 0; i <= 400; i++) {
      const time = axis.time(i / 400);
      assert.ok(time > before, 'time goes on from left to right');
      before = time;
      near(axis.x(time), i / 400);
    }
    for (const [a, b] of pauses) assert.ok(axis.x(b) - axis.x(a) < 0.03, 'a pause is narrow');
  }
});

test('an axis copes with nothing but a pause, and with no time at all', () => {
  const axis = new Axis(0, 1000, [[-500, 1000]]);
  near(axis.x(500), 0.5);
  near(axis.time(0.5), 500);
  assert.ok(Number.isFinite(new Axis(5, 5).x(5)));
});

test('a pause of the townsfolk keeps its real width, unless it is very long', () => {
  const M = 60_000;
  const now = 100 * M;
  // A quiet time of 10 minutes, of which the townsfolk were paused for 6.
  assert.deepEqual(unfold([[10 * M, 20 * M]], [[12 * M, 18 * M]], now), [], 'what is left either side is too short to fold');
  assert.deepEqual(unfold([[10 * M, 30 * M]], [[12 * M, 18 * M]], now), [[18 * M, 30 * M]]);
  assert.deepEqual(unfold([[10 * M, 30 * M]], [[15 * M, 0]], 30 * M), [[10 * M, 15 * M]], 'a pause that goes on lasts until now');
  assert.deepEqual(unfold([[10 * M, 90 * M]], [[20 * M, 30 * M], [40 * M, 50 * M]], now), [[10 * M, 20 * M], [30 * M, 40 * M], [50 * M, 90 * M]]);
  // Paused overnight is folded like any other night.
  assert.deepEqual(unfold([[0, 99 * M]], [[1 * M, 98 * M]], now), [[0, 99 * M]]);
  assert.deepEqual(unfold([[0, 9 * M]], [], now), [[0, 9 * M]]);
  // On the axis, the paused stretch is as wide as its time.
  const axis = new Axis(0, 40 * M, unfold([[10 * M, 30 * M]], [[12 * M, 18 * M]], 40 * M));
  near(axis.x(18 * M) - axis.x(12 * M), (6 * M) / (28 * M) * (1 - 0.025));
});

test('what is paused under the pointer', () => {
  const paused = [[1000, 2000], [5000, 0]];
  assert.equal(pausedAt(paused, 1500, 9000), 'Townsfolk paused for 1 second');
  assert.equal(pausedAt(paused, 8000, 129_000), 'Townsfolk paused, 2 minutes so far');
  assert.equal(pausedAt([[0, 400]], 200, 9000), 'Townsfolk paused for a moment');
  assert.equal(pausedAt(paused, 3000, 9000), '');
  assert.equal(pausedAt([[1000, 61_000, 1]], 1500, 99_000), 'Townsfolk asleep for 1 minute, as nobody was watching');
  assert.equal(pausedAt([[1000, 0, 1]], 1500, 61_000), 'Townsfolk asleep, as nobody is watching');
});

test('a doze is folded like any quiet time', () => {
  const M = 60_000;
  assert.deepEqual(unfold([[10 * M, 30 * M]], [[12 * M, 18 * M, 1]], 40 * M), [[10 * M, 30 * M]]);
});

test('how long ago', () => {
  assert.deepEqual([-50, 1400, 59_000, 119_000, 7_300_000, 200_000_000].map(agoText), ['just now', '1 second ago', '59 seconds ago', '1 minute ago', '2 hours ago', '2 days ago']);
});

let asked, shown, lives, failures, rewind;
beforeEach(() => {
  [asked, shown, lives, failures] = [[], [], 0, []];
  globalThis.fetch = (url, options) => {
    assert.equal(options, undefined, 'looking back only ever reads');
    return new Promise((answer) => asked.push({ url, answer: (state, ok = true) => {
      answer({ ok, json: async () => state, text: async () => state });
      return new Promise((r) => setTimeout(r));
    } }));
  };
  rewind = new Rewind({
    show: (tables, moment, quiet) => shown.push([tables, moment.seq, quiet]),
    live: () => (lives += 1),
    failed: (moment) => failures.push(moment.problem),
  }, (state) => `town ${state.seq}`);
});
const state = (seq, more) => ({ seq, time: seq * 1000, last: { text: `change ${seq}` }, ...more });

test('dragging asks one question at a time, and skips what has been passed', async () => {
  for (const t of [5000, 4000, 3000, 2000.4]) rewind.to(t);
  assert.deepEqual(asked.map((a) => a.url), ['/api/state?at=5000']);
  assert.equal(rewind.past.time, 2000.4, 'the slider never waits');
  await asked[0].answer(state(5));
  assert.deepEqual(asked.map((a) => a.url), ['/api/state?at=5000', '/api/state?at=2000']);
  assert.equal(rewind.past.time, 2000.4, 'an answer to an older question does not pull the slider back');
  await asked[1].answer(state(2));
  assert.deepEqual(shown, [['town 5', 5, true], ['town 2', 2, true]]);
  assert.deepEqual(rewind.past, { time: 2000.4, seq: 2, text: 'change 2' });
});

test('Live wins from an answer that is still on its way', async () => {
  rewind.to(5000);
  rewind.live();
  assert.equal(lives, 1);
  await asked[0].answer(state(5));
  assert.deepEqual(shown, []);
  assert.equal(rewind.past, null);
  rewind.live();
  assert.equal(lives, 1, 'already there');
  rewind.to(4000); // and it still works afterwards
  await asked[1].answer(state(4));
  assert.deepEqual(shown, [['town 4', 4, true]]);
});

test('stepping goes change by change, and ends up live', async () => {
  rewind.step(1, 9);
  assert.equal(asked.length, 0, 'there is nothing after now');
  rewind.step(-1, 9);
  assert.equal(asked[0].url, '/api/state?seq=9&step=-1');
  await asked[0].answer(state(8));
  assert.deepEqual(rewind.past, { time: 8000, seq: 8, text: 'change 8' });
  rewind.step(1, 9);
  assert.equal(asked[1].url, '/api/state?seq=8&step=1');
  await asked[1].answer(state(9, { newest: true }));
  assert.equal(rewind.past, null);
  assert.equal(lives, 1);
  assert.deepEqual(shown, [['town 8', 8, false]]);
});

test('a moment that cannot be had is said, and the next one works', async () => {
  rewind.to(5000);
  await asked[0].answer("That moment couldn't be read from the history.", false);
  assert.deepEqual(failures, ["That moment couldn't be read from the history."]);
  rewind.to(4000);
  await asked[1].answer(state(4));
  assert.equal(shown.length, 1);
  assert.equal(rewind.past.problem, undefined);
});
