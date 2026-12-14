// The public demo starts its town afresh now and then: every 30 minutes, and
// sooner if the history grows too big. The demo's front door says when, and
// which town this is (GET /api/fresh). This shows the time left, and once a new
// town is live, loads the page again, so it carries on by itself. The record
// numbers start over in a new town, so nothing the page holds is any good then.
//
// Locally (docker compose up) there is no /api/fresh, and this does nothing.

const MINUTE = 60_000;

// freshText says when the town starts afresh: { left } is milliseconds, or -1 if
// only the size of its history decides (maxHistory, bytes).
export function freshText({ left, maxHistory = 0 }) {
  const worst = ', so do your worst.';
  if (left < 0) return `The town starts afresh when its history passes ${Math.round(maxHistory / 1e6)} MB${worst}`;
  if (left <= 0) return 'Making a fresh town…';
  if (left >= MINUTE) {
    const m = Math.round(left / MINUTE);
    return `The town starts afresh in ${m} minute${m === 1 ? '' : 's'}${worst}`;
  }
  const s = Math.ceil(left / 1000);
  return `The town starts afresh in ${s} second${s === 1 ? '' : 's'}.`;
}

function aboutText({ every, maxHistory }) {
  const when = [every && `every ${Math.round(every / MINUTE)} minutes`, maxHistory && `${every ? 'sooner ' : ''}if its history passes ${Math.round(maxHistory / 1e6)} MB`].filter(Boolean).join(', and ');
  return `This is a public demo. The town goes back to how it was baked ${when}. This page follows by itself.`;
}

export class Fresh {
  // sign shows the time left (or null to show nothing). The rest is for tests.
  constructor(sign, { now = Date.now, ask = askGate, reload = () => location.reload() } = {}) {
    this.sign = sign;
    this.now = now;
    this.ask = ask;
    this.reload = reload;
    this.town = null; // which town this page shows
    this.deadline = null; // when it starts afresh, by this page's clock. null: never by time.
    this.asked = 0;
    this.stumbled = false; // the live stream was lost
    this.resetting = false; // the time is up, or the town is away: a fresh one is on its way
    this.moved = false; // the front door has a new town
  }

  // start asks the front door, and if the town starts afresh now and then, shows
  // when and keeps watch.
  async start() {
    const a = await this.ask().catch(() => null);
    if (!a) return;
    this.town = a.town;
    this.take(a);
    this.timer = setInterval(() => this.tick(), 1000);
    this.timer.unref?.(); // in tests
    this.show();
  }

  take(a) {
    this.asked = this.now();
    this.answer = a;
    this.deadline = a.in >= 0 ? this.now() + a.in : null;
  }

  // lost hears that the live stream was lost: maybe the town is starting afresh
  // early (its history grew too big). found hears it is back.
  lost() {
    this.stumbled = true;
  }

  found() {
    if (!this.stumbled) return;
    this.stumbled = false;
    if (this.town !== null) this.check(); // the stream may have found a new town
  }

  async tick() {
    if (this.town === null) return;
    const due = this.deadline !== null && this.now() >= this.deadline;
    this.resetting = due || this.moved;
    this.show();
    // Ask while waiting for the new town, and once a minute anyway, so the page's
    // clock doesn't drift from the gate's.
    if (due || this.stumbled || this.now() - this.asked >= MINUTE) await this.check();
  }

  async check() {
    if (this.checking) return;
    this.checking = true;
    try {
      const a = await this.ask().catch(() => null);
      if (!a) return;
      if (a.town !== this.town) {
        this.moved = true; // there is a new town, maybe not live yet
        this.resetting = true;
        this.show();
        if (a.ready) this.reload();
        return;
      }
      this.take(a);
    } finally {
      this.checking = false;
    }
  }

  show() {
    if (!this.sign || !this.answer) return;
    const left = this.resetting ? 0 : this.deadline === null ? -1 : Math.max(1, this.deadline - this.now());
    this.sign.hidden = false;
    const text = freshText({ left, maxHistory: this.answer.maxHistory });
    if (this.sign.textContent !== text) this.sign.textContent = text;
    this.sign.title = aboutText(this.answer);
    if (this.sign.dataset) this.sign.dataset.soon = String(left >= 0 && left < MINUTE);
  }
}

async function askGate() {
  const res = await fetch('/api/fresh', { cache: 'no-store' });
  if (!res.ok || !(res.headers.get('Content-Type') ?? '').includes('json')) return null;
  return res.json();
}
