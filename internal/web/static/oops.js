// The undo bar: what just happened, and one button to take it back.
//
// It is driven by the change feed and not by the buttons on this page, so a DELETE
// typed in psql brings it up just the same.
import { el } from './feed.js';
import { undoIcon } from './sprites.js';
import { clockText } from './timeline.js';

const OFFER = 30_000; // how long it stays. The list keeps the button for good.
const ANSWER = 12_000;
const RECENT = 20_000; // how old a change may be to be offered by a page that has just loaded

export const NOTHING = 'Nothing happened this time. There was nothing left to ruin.';

// The townsfolk sign what they do. Anything else is somebody's doing, whether it
// came from a button here or from psql, and may well have been a mistake.
const byHand = (r) => r.kind === 'change' && !r.townsfolk;

// post sends a request that changes something. It returns the answer, or throws an
// Error with a sentence that can be shown.
export async function post(path) {
  let res;
  try {
    res = await fetch(path, { method: 'POST' });
  } catch {
    throw new Error("Undo Town doesn't answer. Is it still running?");
  }
  if (!res.ok) throw new Error((await res.text()).trim());
  return res.json();
}

export const strike = (id) => post(`/api/disasters/${id}`);

const sentences = (text, left = '') => `${text.replace(/\.$/, '')}. ${left}`.trim();

export class Oops {
  // before is called when something is about to be undone.
  constructor(bar, before = () => {}) {
    this.bar = bar;
    this.before = before;
    this.text = el('p', { className: 'oops-text' });
    this.more = el('p', { className: 'oops-more' });
    this.button = el('button', { type: 'button', className: 'undo', title: 'Ctrl+Z' }, undoIcon(), el('span', { textContent: 'Undo' }));
    this.clock = el('div', { className: 'oops-clock' });
    const close = el('button', { type: 'button', className: 'oops-close', ariaLabel: 'Close', textContent: '×' });
    // Only the words are announced, not the buttons.
    const words = el('div', { className: 'oops-words', role: 'status' }, this.text, this.more);
    bar.append(words, this.button, close, this.clock);

    this.button.addEventListener('click', () => this.undo());
    close.addEventListener('click', () => this.hide());
    this.clock.addEventListener('animationend', () => this.hide());
    addEventListener('keydown', (e) => {
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key.toLowerCase() === 'z' && this.seq && !this.busy) {
        e.preventDefault();
        this.undo();
      }
    });
    this.seq = 0; // the record that the button would undo, or 0
    this.what = ''; // that record in words
    this.newest = 0; // the newest record ever offered
    this.repairs = 0; // how many repairs the stream has told about
  }

  // hear takes in a record from the live stream. A restore that changed something is
  // the newest thing done by hand, so it takes over the bar like any other: Undo and
  // Ctrl+Z always take back the last thing, never an older one under it.
  hear(record) {
    if (record.undoes || record.restores) this.repairs += 1;
    if (record.undoes) this.settled(record.undoes, record.text, record.left);
    else if (!byHand(record)) return;
    else if (!record.same) this.offer(record);
    else this.say(record.total ? `${record.text}.` : NOTHING);
  }

  // catchUp looks through a list of records, newest first, for something that
  // happened moments ago. One that made no difference doesn't hide what came before.
  catchUp(records) {
    const latest = records.find((r) => byHand(r) && (r.undoes || !r.same));
    if (latest && !latest.undoes && !latest.undone && Date.now() - latest.time < RECENT) this.offer(latest);
  }

  // offer shows a change with an Undo button.
  offer(record) {
    if (record.seq <= this.newest) return;
    this.newest = record.seq;
    this.seq = record.seq;
    this.what = record.text;
    this.busy = false;
    // A restore may replace newer values, so it can be undone from here as well.
    if (record.restores) {
      // Say which moment it came from. One row of a change taken back is like an undo.
      const { time, row } = record.restores;
      this.show('done', this.what, row ? (record.left ?? '') : sentences(`As it was at ${clockText(time)}`, record.left), OFFER);
    }
    else this.show('offer', this.what, '', OFFER);
  }

  // settled shows how the undo of record seq went, whoever asked for it.
  settled(seq, text, left = '') {
    this.busy = false;
    if (this.seq && this.seq !== seq) {
      this.say(sentences(text, left));
      return;
    }
    this.seq = 0;
    this.show('done', text, left, left ? ANSWER * 2 : ANSWER);
  }

  // say shows a notice. While there is something to undo, that matters more, so
  // then the notice goes underneath and the button stays.
  say(text) {
    if (this.busy) return; // the answer to the undo is about to take its place
    if (this.seq) this.show('offer', this.what, text, OFFER);
    else this.show('note', text, '', ANSWER);
  }

  // repair asks for something else to be put back: one row of a change, or a row or a
  // table as it was. The record of it comes with the stream, and brings the button to
  // undo it again.
  async repair(path) {
    if (this.busy) return;
    this.before();
    this.busy = true;
    const { repairs } = this;
    const slow = setTimeout(() => this.show('busy', 'Putting it back', '', OFFER), 400);
    let state = 'done';
    let text;
    let left;
    try {
      const res = await post(path);
      [text, left] = [res.text, res.left];
      if (!res.changed) state = 'note';
    } catch (err) {
      [state, text, left] = ['failed', "That didn't work.", err.message];
    }
    clearTimeout(slow);
    this.busy = false;
    if (state === 'done' && this.repairs > repairs) return; // the stream was quicker
    // Something was put back, and its record is on the way with the stream to take
    // over the bar. Until then, an older offer mustn't sit on top of it.
    if (state === 'done') this.seq = 0;
    if (this.seq) this.say(sentences(text, left));
    else this.show(state, text, left ?? '', left ? ANSWER * 2 : ANSWER);
  }

  // undo takes back a record, from the bar or from the list.
  async undo(seq = this.seq, what = this.what) {
    if (this.busy) return;
    this.before();
    this.busy = true;
    this.bar.dataset.state = 'busy';
    this.button.disabled = true;
    // Undo is quick, so only mention the wait if there is one.
    const slow = setTimeout(() => this.show('busy', 'Putting it back', '', OFFER), 400);
    try {
      const res = await post(`/api/undo/${seq}`);
      clearTimeout(slow);
      this.settled(seq, res.text, res.left);
    } catch (err) {
      clearTimeout(slow);
      this.busy = false;
      if (this.seq && this.seq !== seq) {
        this.say(`That undo didn't work. ${err.message}`);
        return;
      }
      this.what = what;
      this.seq = seq; // so that the button tries again
      this.show('failed', "That didn't work.", err.message, OFFER);
    }
  }

  show(state, text, more, time) {
    const { bar } = this;
    bar.dataset.state = state;
    this.text.textContent = text;
    this.more.textContent = more;
    this.more.hidden = !more;
    this.button.hidden = !this.seq || state === 'busy';
    this.button.disabled = false;
    this.button.lastChild.textContent = state === 'failed' ? 'Try again' : 'Undo';
    // Start the slide and the clock from the beginning.
    this.clock.style.animation = 'none';
    if (bar.hidden) bar.hidden = false;
    void bar.offsetWidth;
    this.clock.style.animation = '';
    this.clock.style.animationDuration = `${time}ms`;
    bar.classList.add('in');
  }

  hide() {
    this.seq = 0;
    this.bar.classList.remove('in');
    this.button.disabled = true;
  }
}
