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

// A page with a pretend clock and a pretend gate. p.away says nobody is there
// (dozing or hidden); p.back() is somebody coming back.
function page(answers) {
  const p = { clock: 1_000_000, reloads: 0, asked: 0, away: false, waiting: [], sign: { hidden: true, textContent: '', title: '' } };
  p.fresh = new Fresh(p.sign, {
    now: () => p.clock,
    ask: async () => {
      p.asked += 1;
      const a = answers();
      return a && { ...a };
    },
    reload: () => (p.reloads += 1),
    away: () => p.away,
    whenBack: (then) => p.waiting.push(then),
  });
  p.back = async () => {
    p.away = false;
    for (const then of p.waiting.splice(0)) await then();
  };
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

// A page left open with nobody there must not load the fresh town by itself: that
// would open a live stream and wake the townsfolk (and keep the small public
// container awake) for nobody.
test('a dozing page neither asks nor loads at a fresh start until somebody is there', async () => {
  let answer = { ready: true, town: 1, in: 2 * MIN, every: 30 * MIN, maxHistory: 0 };
  const p = page(() => answer);
  await p.fresh.start();
  const asked = p.asked;

  p.away = true; // the recorder said bye, and nobody has moved the mouse since
  answer = { ready: true, town: 2, in: 30 * MIN, every: 30 * MIN, maxHistory: 0 };
  for (let s = 0; s < 5 * 60; s++) {
    p.clock += 1000;
    await p.fresh.tick();
  }
  assert.equal(p.asked, asked, 'it asked the gate while nobody was there');
  assert.equal(p.reloads, 0, 'it loaded the fresh town while nobody was there');
  assert.equal(p.sign.textContent, 'Time for a fresh town. Move the mouse to see it.');
  assert.equal(p.waiting.length, 1, 'it waits for somebody, once');

  // A stream that is lost meanwhile doesn't make it ask either.
  p.fresh.lost();
  p.clock += 1000;
  await p.fresh.tick();
  assert.equal(p.asked, asked);

  await p.back();
  assert.equal(p.asked, asked + 1, 'somebody came back: it asks once');
  assert.equal(p.reloads, 1, 'and loads the fresh town');
});

test('a hidden page asks nothing, and catches up when it is shown', async () => {
  const answer = { ready: true, town: 1, in: 20 * MIN, every: 30 * MIN, maxHistory: 0 };
  const p = page(() => answer);
  await p.fresh.start();
  const asked = p.asked;
  p.away = true;
  for (let s = 0; s < 10 * 60; s++) {
    p.clock += 1000;
    await p.fresh.tick();
  }
  assert.equal(p.asked, asked, 'no asking once a minute while hidden');
  assert.match(p.sign.textContent, /in 10 minutes/, 'it still counts down');
  await p.back();
  assert.equal(p.asked, asked + 1);
  assert.equal(p.reloads, 0, 'the same town: nothing to load');
  assert.match(p.sign.textContent, /in 10 minutes/);
});

test('a page that is left while it asks waits before loading the fresh town', async () => {
  let answer = { ready: true, town: 1, in: MIN, every: 30 * MIN, maxHistory: 0 };
  let leave = false;
  const p = page(() => {
    if (leave) p.away = true; // the answer comes after the tab was hidden
    leave = false;
    return answer;
  });
  await p.fresh.start();
  answer = { ready: true, town: 2, in: 30 * MIN, every: 30 * MIN, maxHistory: 0 };
  leave = true;
  p.clock += MIN;
  await p.fresh.tick();
  assert.equal(p.reloads, 0);
  assert.equal(p.waiting.length, 1);
  await p.back();
  assert.equal(p.reloads, 1);
});

// The lists mark a change that just arrived with the class "fresh". The notice
// once had that class too, so its pale small print was given to every new entry
// in "What happened" and in a house's story.
test("the notice's style isn't given to new entries in the lists", async () => {
  const { readFile } = await import('node:fs/promises');
  const css = await readFile(new URL('./static/style.css', import.meta.url), 'utf8');
  const html = await readFile(new URL('./static/index.html', import.meta.url), 'utf8');
  const notice = /<p id="fresh"[^>]*class="([^"]*)"/.exec(html);
  assert.ok(notice, 'the page has the notice');
  for (const name of notice[1].split(/\s+/)) {
    assert.notEqual(name, 'fresh', 'the notice shares its class with new list entries');
  }
  const bare = css.split('\n').filter((line) => /(^|[\s,>+~])\.fresh\b/.test(line));
  assert.deepEqual(bare, [], 'a rule for .fresh alone also styles every new entry');
});
