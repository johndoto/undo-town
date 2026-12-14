// Tests of the public demo's fresh starts, as the page sees them:
// node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { test } from 'node:test';

const { Fresh, freshText } = await import('./static/fresh.js');

const MIN = 60_000;

test('the time until a fresh town, in words', () => {
  assert.equal(freshText({ left: 23 * MIN + 10_000 }), 'The town starts afresh in 23 minutes, so do your worst.');
  assert.equal(freshText({ left: 90_000 }), 'The town starts afresh in 2 minutes, so do your worst.');
  assert.equal(freshText({ left: 61_000 }), 'The town starts afresh in 1 minute, so do your worst.');
  assert.equal(freshText({ left: 45_000 }), 'The town starts afresh in 45 seconds.');
  assert.equal(freshText({ left: 1_000 }), 'The town starts afresh in 1 second.');
  assert.equal(freshText({ left: 0 }), 'Making a fresh town…');
  assert.equal(freshText({ left: -1, maxHistory: 64e6 }), 'The town starts afresh when its history passes 64 MB, so do your worst.');
});

// A page with a pretend clock and a pretend gate.
function page(answers) {
  const p = { clock: 1_000_000, reloads: 0, asked: 0, sign: { hidden: true, textContent: '', title: '' } };
  p.fresh = new Fresh(p.sign, {
    now: () => p.clock,
    ask: async () => {
      p.asked += 1;
      const a = answers();
      return a && { ...a };
    },
    reload: () => (p.reloads += 1),
  });
  return p;
}

test('the page shows the time left, and follows the town to its next life', async () => {
  let answer = { ready: true, town: 1, in: 30 * MIN, every: 30 * MIN, maxHistory: 0 };
  const p = page(() => answer);
  await p.fresh.start();
  assert.equal(p.sign.hidden, false);
  assert.match(p.sign.textContent, /in 30 minutes/);
  assert.match(p.sign.title, /every 30 minutes/);

  p.clock += 29 * MIN;
  await p.fresh.tick();
  assert.match(p.sign.textContent, /in 1 minute/);
  const asked = p.asked;

  // The time is up: it asks the gate until there is a new town that is live.
  p.clock += MIN;
  answer = { ready: false, town: 2, in: 30 * MIN, every: 30 * MIN };
  await p.fresh.tick();
  assert.ok(p.asked > asked);
  assert.equal(p.sign.textContent, 'Making a fresh town…');
  assert.equal(p.fresh.resetting, true);
  assert.equal(p.reloads, 0, 'not before the new town is live');
  answer = { ...answer, ready: true };
  p.clock += 1000;
  await p.fresh.tick();
  assert.equal(p.reloads, 1);
});

test('a stream that is lost may mean a fresh start that came early', async () => {
  let answer = { ready: true, town: 1, in: 20 * MIN, every: 30 * MIN, maxHistory: 64e6 };
  const p = page(() => answer);
  await p.fresh.start();
  p.fresh.lost();
  p.clock += 1000;
  await p.fresh.tick();
  assert.equal(p.reloads, 0, 'the same town is still there: the recorder only stumbled');
  assert.equal(p.fresh.resetting, false);

  answer = { ready: true, town: 2, in: 30 * MIN, every: 30 * MIN, maxHistory: 64e6 };
  p.clock += 1000;
  await p.fresh.tick();
  assert.equal(p.reloads, 1);
});

test('without fresh starts the page says nothing', async () => {
  const p = page(() => null);
  await p.fresh.start();
  assert.equal(p.sign.hidden, true);
  p.clock += 99 * MIN;
  await p.fresh.tick();
  assert.equal(p.reloads, 0);
});
