// The undo bar: what just happened, and one button to take it back.
//
// It is driven by the change feed and not by the buttons on this page, so a DELETE
// typed in psql brings it up just the same.
import { el } from './feed.js';
import { undoIcon } from './sprites.js';

const OFFER = 30_000; // how long it stays. The list keeps the button for good.
const ANSWER = 12_000;

// post sends a request that changes something. It returns the answer, or throws an
// Error with a sentence that can be shown.
async function post(path) {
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

export class Oops {
  constructor(bar) {
    this.bar = bar;
    this.text = el('p', { className: 'oops-text' });
    this.more = el('p', { className: 'oops-more' });
    this.button = el('button', { type: 'button', className: 'undo', title: 'Ctrl+Z' }, undoIcon(), el('span', { textContent: 'Undo' }));
    this.clock = el('div', { className: 'oops-clock' });
    const close = el('button', { type: 'button', className: 'oops-close', ariaLabel: 'Close', textContent: '×' });
    // Only the words are announced, not the buttons.
    const words = el('div', { className: 'oops-words', role: 'status' }, this.text, this.more);
    bar.append(words, this.button, close, this.clock);

    this.button.addEventListener('click', () => this.undo(this.seq));
    close.addEventListener('click', () => this.hide());
    this.clock.addEventListener('animationend', () => this.hide());
    addEventListener('keydown', (e) => {
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key.toLowerCase() === 'z' && this.seq && !this.busy) {
        e.preventDefault();
        this.undo(this.seq);
      }
    });
    this.seq = 0; // the record that the button would undo, or 0
    this.newest = 0; // the newest record ever offered
  }

  // offer shows a change with an Undo button.
  offer(record) {
    if (record.seq <= this.newest) return;
    this.newest = record.seq;
    this.seq = record.seq;
    this.busy = false;
    this.show('offer', record.text, '', OFFER);
  }

  // settled shows how an undo went, whoever asked for it.
  settled(text, left = '') {
    this.seq = 0;
    this.busy = false;
    this.show('done', text, left, left ? ANSWER * 2 : ANSWER);
  }

  say(text) {
    this.seq = 0;
    this.show('note', text, '', ANSWER);
  }

  // undo takes back a record, from the bar or from the list.
  async undo(seq) {
    if (this.busy) return;
    this.busy = true;
    this.bar.dataset.state = 'busy';
    this.button.disabled = true;
    // Undo is quick, so only mention the wait if there is one.
    const slow = setTimeout(() => this.show('busy', 'Putting it back', '', OFFER), 400);
    try {
      const res = await post(`/api/undo/${seq}`);
      clearTimeout(slow);
      this.settled(res.text, res.left);
    } catch (err) {
      clearTimeout(slow);
      this.busy = false;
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
