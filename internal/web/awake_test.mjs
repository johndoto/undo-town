// Tests of when a page counts as having nobody there (dozing or hidden):
// node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { test } from 'node:test';

// A pretend window and document, before awake.js looks for them.
const win = new EventTarget();
const doc = new EventTarget();
doc.hidden = false;
globalThis.addEventListener = win.addEventListener.bind(win);
globalThis.removeEventListener = win.removeEventListener.bind(win);
globalThis.document = doc;
const touch = () => win.dispatchEvent(new Event('pointermove'));
const show = (hidden) => {
  doc.hidden = hidden;
  doc.dispatchEvent(new Event('visibilitychange'));
};

const { away, dozeOff } = await import('./static/awake.js');

test('a page somebody used lately opens its next stream at once', () => {
  touch();
  let opened = 0;
  dozeOff(() => opened++, 60_000);
  assert.equal(opened, 1);
  assert.equal(away(), false);
});

test('a page nobody used dozes until the mouse moves', () => {
  let opened = 0;
  dozeOff(() => opened++, 0);
  assert.equal(opened, 0);
  assert.equal(away(), true, 'dozing counts as nobody there');
  touch();
  assert.equal(opened, 1);
  assert.equal(away(), false);
  touch();
  assert.equal(opened, 1, 'once');
});

test('a hidden tab is away, and a dozing one wakes when it is shown', () => {
  show(true);
  assert.equal(away(), true);
  let opened = 0;
  dozeOff(() => opened++, 60_000); // used lately, but hidden
  assert.equal(opened, 0);
  touch(); // a stray event from a hidden tab is nobody
  assert.equal(opened, 0);
  show(false);
  assert.equal(opened, 1);
  assert.equal(away(), false);
});
