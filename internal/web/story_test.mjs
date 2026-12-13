// Tests of "what happened to this", without a browser: node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { test } from 'node:test';

const { columnsThatDiffer, rowsThatDiffer, rowQuery, touches } = await import('./static/data.js');
const { undoneIn, where } = await import('./static/story.js');

const house = (id, roof = 'red') => ({ id, name: `${id} Fern Road`, roof, note: null });
const town = (...houses) => ({ buildings: new Map(houses.map((h) => [h.id, h])) });

test('what is different between then and now', () => {
  const then = town(house('1'), house('2'), house('3'));
  const now = town(house('1'), house('2', 'pink'), house('4'));
  assert.equal(rowsThatDiffer(then.buildings, now.buildings), 3, 'one repainted, one gone and one new');
  assert.equal(rowsThatDiffer(then.buildings, town(house('3'), house('2'), house('1')).buildings), 0, 'the order does not matter');
  assert.equal(rowsThatDiffer(undefined, now.buildings), 3);
  assert.deepEqual(columnsThatDiffer(house('2'), house('2', 'pink')), ['roof']);
  assert.deepEqual(columnsThatDiffer({ a: null }, { a: '' }), ['a'], 'NULL is not an empty text');
});

test('a row is asked for by its whole key', () => {
  assert.equal(rowQuery('buildings', house('7')), 'table=buildings&key=7');
  assert.equal(rowQuery('roads', { x: '3', y: '-5', surface: 'path' }), 'table=roads&key=3&key=-5');
});

test('only changes to this row count', () => {
  const change = (table, old, now, op = 'update') => ({ changes: [{ table, op, old, new: now }] });
  assert.ok(touches(change('buildings', house('1'), house('1', 'pink')), 'buildings', house('1')));
  assert.ok(touches(change('buildings', house('1'), undefined, 'delete'), 'buildings', house('1')));
  assert.ok(touches(change('buildings', undefined, undefined, 'truncate'), 'buildings', house('1')));
  assert.ok(!touches(change('buildings', house('2'), house('2', 'pink')), 'buildings', house('1')));
  assert.ok(!touches(change('people', { id: '1' }, { id: '1' }), 'buildings', house('1')));
  assert.ok(!touches({}, 'buildings', house('1')));
});

test('an undo takes away the button of what it undid, and undoing that brings it back', () => {
  const is = (changes, want) => assert.deepEqual(Object.fromEntries(undoneIn(changes.map(([seq, undoes, partly]) => ({ seq, undoes, partly })))), want);
  is([[9], [5]], {});
  is([[9, 5], [5]], { 5: 'yes' });
  is([[9, 5, true], [5]], { 5: 'partly' });
  is([[12, 9], [9, 5], [5]], { 9: 'yes' });
  is([[14, 12], [12, 9], [9, 5], [5]], { 12: 'yes', 5: 'yes' });
  is([[12, 5], [9, 5, true], [5]], { 5: 'yes' }); // the second try did the rest
});

test('where the slider is among the changes', () => {
  const changes = [{ seq: 9, old: house('1') }, { seq: 5, old: house('1', 'pink'), new: house('1') }, { seq: 2, new: house('1', 'pink') }];
  assert.equal(where(changes, 20, true), 'gone');
  assert.equal(where(changes, 9, true), 'gone');
  assert.equal(where(changes, 8, true), 'there');
  assert.equal(where(changes, 1, true), 'not yet');
  assert.equal(where(changes, 1, false), 'unknown', 'there is more to load');
  assert.equal(where([], 1, true), 'not yet');
});

test('a timestamp is shown to the minute, and in full when pointed at', async () => {
  const { readable } = await import('./static/story.js');
  assert.equal(readable('2011-03-17 16:14:29.187802+00'), '2011-03-17 16:14 UTC');
  assert.equal(readable('2011-03-17 16:14:29+02'), '2011-03-17 16:14 +02');
  assert.equal(readable('2011-03-17 16:14:29.5+05:30'), '2011-03-17 16:14 +05:30');
  assert.equal(readable('2011-03-17 16:14:29'), '2011-03-17 16:14');
  assert.equal(readable('2011-03-17'), '2011-03-17', 'a date alone stays');
  assert.equal(readable('12 Fern Road'), '12 Fern Road');
  assert.equal(readable('2011-03-17 16:14:29 and more'), '2011-03-17 16:14:29 and more', 'only a whole timestamp');
});
