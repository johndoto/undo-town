// Tests of the pause button, with just enough of a page around it to run without a
// browser: node --test "internal/web/*_test.mjs"
import assert from 'node:assert/strict';
import { test } from 'node:test';

// A button as the page's HTML has it: its words already there, without the icon.
class Fake extends EventTarget {
  dataset = {};
  hidden = false;
  className = '';
  kids = [];
  #text = '';
  get textContent() { return this.#text + this.kids.map((k) => k.textContent ?? String(k)).join(''); }
  set textContent(t) { this.#text = t; this.kids = []; }
  append(...c) { this.kids.push(...c); }
  replaceChildren(...c) { this.#text = ''; this.kids = c; }
  icon() { return this.kids.find((k) => k.className === 'hush-icon'); }
  querySelector(s) { return s === '.hush-icon' ? this.icon() ?? null : null; }
}
globalThis.document = { createElement: () => new Fake() };
const { Townsfolk } = await import('./static/townsfolk.js');

const button = () => {
  const b = new Fake();
  b.textContent = 'Pause the townsfolk';
  return b;
};

test('the button has its icon from the start, also while the townsfolk go about their day', () => {
  const b = button();
  const folk = new Townsfolk(b, new Fake(), { changed() {}, failed() {} });
  folk.set({ paused: false });
  assert.equal(b.textContent, 'Pause the townsfolk');
  assert.ok(b.icon(), 'the pause icon is missing');
});

test('the button turns into Resume, with its icon, and back', () => {
  const b = button();
  const folk = new Townsfolk(b, new Fake(), { changed() {}, failed() {} });
  folk.set({ paused: true, since: 1 });
  assert.equal(b.textContent, 'Resume the townsfolk');
  assert.ok(b.icon());
  assert.equal(b.dataset.paused, 'true');
  folk.set({ paused: false });
  assert.equal(b.textContent, 'Pause the townsfolk');
  assert.ok(b.icon());
});
