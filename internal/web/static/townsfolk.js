// The pause button for the townsfolk. The switch is kept in the database, so the page
// only shows what the recorder says and asks it to flip the switch. Pausing stops
// ordinary life and nothing else: changes in psql, the disasters and Undo go on record
// as always.
import { el } from './feed.js';
import { post } from './oops.js';
import { clockText } from './timeline.js';

export class Townsfolk {
  // on = {
  //   changed(state)  they were paused or went on: { paused, since }
  //   failed(text)    the switch couldn't be flipped
  // }
  constructor(button, sign, on) {
    this.button = button;
    this.sign = sign;
    this.on = on;
    this.state = null; // not known yet
    this.flipped = 0; // when we last flipped it, so older news can be told apart
    button.addEventListener('click', () => this.flip());
    this.show();
  }

  // load asks how things are, as the page opens.
  async load() {
    try {
      const res = await fetch('/api/townsfolk');
      if (res.ok) this.set(await res.json());
    } catch {
      // the recorder is away, which the page says elsewhere
    }
  }

  // hear takes the state that comes with the numbers every second.
  hear(state) {
    if (!state || Date.now() - this.flipped < 2500) return; // that may have been sent before the click
    this.set(state);
  }

  async flip() {
    const pause = !this.state?.paused;
    this.button.disabled = true;
    try {
      const state = await post(`/api/townsfolk/${pause ? 'pause' : 'resume'}`);
      this.flipped = Date.now();
      this.set(state);
    } catch (err) {
      this.on.failed(err.message);
    }
    this.button.disabled = false;
  }

  set(state) {
    const was = this.state;
    this.state = { paused: Boolean(state.paused), since: state.since ?? 0, asleep: Boolean(state.asleep) };
    if (was && was.paused === this.state.paused && was.since === this.state.since && was.asleep === this.state.asleep) return;
    this.show();
    this.on.changed(this.state);
  }

  show() {
    const { button, sign, state } = this;
    const paused = Boolean(state?.paused);
    button.hidden = !state;
    button.ariaPressed = String(paused);
    button.dataset.paused = String(paused);
    const label = paused ? 'Resume the townsfolk' : 'Pause the townsfolk';
    // The page's HTML has the words without the icon, so look for both.
    if (button.textContent !== label || !button.querySelector('.hush-icon')) button.replaceChildren(el('span', { className: 'hush-icon', ariaHidden: 'true' }), label);
    button.title = paused
      ? 'Let ordinary life go on again'
      : 'Stop ordinary life for a while. Nothing happens in town until you press Resume, but whatever you do yourself, here or in psql, still goes on record and can be undone.';
    sign.hidden = !paused;
    if (paused && state.asleep) {
      // The public demo: they dozed off while no page was open, and wake when one is.
      sign.replaceChildren(el('b', { textContent: `Asleep since ${clockText(state.since)}` }), el('span', { textContent: 'Nobody was watching. They wake up now you are.' }));
    } else if (paused) {
      sign.replaceChildren(el('b', { textContent: `Paused since ${clockText(state.since)}` }), el('span', { textContent: 'Your own changes still go on record.' }));
    }
  }
}
