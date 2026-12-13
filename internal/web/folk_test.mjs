// Tests of the people in the streets, without a browser: node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { test } from 'node:test';

const { Folk } = await import('./static/folk.js');

const GATES = ['0,5', '39,5', '0,21', '39,21'];

// A small town like the real one: two long roads with gates at both ends, joined by a
// street, and a row of houses along the top road.
function town() {
  const roads = new Map();
  for (let x = 0; x < 40; x++) {
    roads.set(`${x},5`, 'stone');
    roads.set(`${x},21`, 'stone');
  }
  for (let y = 6; y < 21; y++) roads.set(`18,${y}`, 'stone');
  const buildings = new Map();
  for (let i = 0; i < 8; i++) {
    const id = String(i + 1);
    buildings.set(id, { row: { id, kind: 'house', x: String(3 + i * 4), y: '4' } });
  }
  return { roads, buildings, shops: new Map(), fountain: null, puff() {} };
}

const people = (n) => Array.from({ length: n }, (_, i) => ({ id: String(100 + i), home_id: String((i % 8) + 1), mood: 'happy' }));

test('people who come back while the townsfolk are paused are spread out, not piled at the gates', () => {
  const folk = new Folk(town());
  folk.still = true;
  const now = 1000;
  for (const row of people(56)) folk.put(row, false, now); // an Undo puts them back, not quietly
  const outside = [...folk.all.values()].filter((p) => p.state !== 'home');
  const atGates = outside.filter((p) => GATES.includes(p.tile));
  assert.ok(outside.length > 0, 'some people are out in the streets');
  assert.ok(atGates.length <= outside.length / 4, `${atGates.length} of ${outside.length} people stand at a gate`);
  assert.ok(new Set(outside.map((p) => p.tile)).size > 10, 'they stand all over the town');

  // And they stay where they are until the townsfolk go on.
  const where = new Map([...folk.all].map(([id, p]) => [id, [p.x, p.y, p.state]]));
  for (let t = 0; t < 600; t++) folk.move(0.05, 0, now + t * 50);
  for (const [id, p] of folk.all) assert.deepEqual([p.x, p.y, p.state], where.get(id), `person ${id} stood still`);
});

test('a newcomer while the town is running comes in over a main road and walks home', () => {
  const folk = new Folk(town());
  folk.put(people(1)[0], false, 1000);
  const p = folk.all.get('100');
  assert.ok(GATES.includes(p.tile), `came in at ${p.tile}`);
  assert.equal(p.state, 'walk');
  assert.equal(p.path.at(-1), folk.doorOf('1'));
});

test('once the townsfolk go on, people who came back during the pause get moving', () => {
  const folk = new Folk(town());
  folk.still = true;
  for (const row of people(20)) folk.put(row, false, 1000);
  folk.still = false;
  // Somebody indoors may step out and go straight back in, so look all along, not just at the end.
  const at = (p) => `${p.x},${p.y},${p.state}`;
  const before = new Map([...folk.all].map(([id, p]) => [id, at(p)]));
  const moved = new Set();
  for (let t = 0; t < 400; t++) {
    folk.move(0.05, 0, 1000 + t * 100);
    for (const [id, p] of folk.all) if (at(p) !== before.get(id)) moved.add(id);
  }
  assert.equal(moved.size, 20, `${moved.size} of 20 did something`);
});
