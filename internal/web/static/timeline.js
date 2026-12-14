// The slider under the town: what happened when, and which moment is in view.
import { away } from './awake.js';
import { BIG, el } from './feed.js';

const PAUSE = 0.025; // how much of the width a long pause gets, however long it was
const MINUTE = 60_000;
const TICKS = [5_000, 10_000, 30_000, MINUTE, 2 * MINUTE, 5 * MINUTE, 10 * MINUTE, 15 * MINUTE, 30 * MINUTE, 60 * MINUTE, 120 * MINUTE, 360 * MINUTE, 720 * MINUTE, 1440 * MINUTE];

// Axis turns times into places from 0 to 1 and back. A long time in which nothing
// was recorded, such as a night with the computer off, is folded up.
export class Axis {
  constructor(from, to, pauses = []) {
    this.from = from;
    this.to = Math.max(to, from + 1);
    this.pieces = [];
    const inside = pauses.map(([a, b]) => [Math.max(a, this.from), Math.min(b, this.to)]).filter(([a, b]) => b > a);
    const busy = this.to - this.from - inside.reduce((n, [a, b]) => n + b - a, 0);
    const wide = busy > 0 ? Math.min(PAUSE, 0.5 / (inside.length || 1)) : 1 / inside.length;
    const left = 1 - wide * inside.length;
    let [t, x] = [this.from, 0];
    const piece = (until, width, pause) => {
      if (until > t) this.pieces.push({ t0: t, t1: until, x0: x, x1: x + width, pause });
      [t, x] = [until, x + width];
    };
    for (const [a, b] of inside) {
      if (a > t) piece(a, ((a - t) / busy) * left, false);
      piece(b, wide, true);
    }
    if (this.to > t) piece(this.to, 1 - x, false);
  }

  x(time) {
    const p = this.pieces.find(({ t1 }) => time <= t1) ?? this.pieces.at(-1);
    return Math.min(Math.max(p.x0 + ((time - p.t0) / (p.t1 - p.t0)) * (p.x1 - p.x0), 0), 1);
  }

  time(x) {
    const p = this.pieces.find(({ x1 }) => x <= x1) ?? this.pieces.at(-1);
    return Math.min(Math.max(p.t0 + ((x - p.x0) / (p.x1 - p.x0)) * (p.t1 - p.t0), this.from), this.to);
  }
}

const FOLD = 3 * MINUTE; // the shortest quiet time that the recorder folds up
const LONG_PAUSE = 60 * MINUTE;

// unfold takes the paused stretches of the townsfolk out of the folds. Of course
// nothing happens while they are paused, but somebody who pressed Pause wants to see
// that time, not have it folded away. A pause of more than an hour is folded like any
// other quiet time. A pause that goes on (with an end of 0) lasts until now. So is a
// doze (a third number, 1): the townsfolk dozed off because nobody was watching.
export function unfold(folds, paused, now) {
  const cuts = paused.filter(([, , asleep]) => !asleep).map(([a, b]) => [a, b || now]).filter(([a, b]) => b - a <= LONG_PAUSE);
  let out = folds;
  for (const [p, q] of cuts) {
    out = out.flatMap(([a, b]) => (q <= a || p >= b ? [[a, b]] : [[a, p], [q, b]]));
  }
  return out.filter(([a, b]) => b - a >= FOLD);
}

// pausedAt says whether the townsfolk were paused at a moment, and for how long,
// or gives "" if they weren't.
export function pausedAt(paused, time, now) {
  const found = paused.find(([a, b]) => time >= a && time <= (b || now));
  if (!found) return '';
  const [a, b, asleep] = found;
  const long = agoText((b || now) - a).replace(/ ago$/, '').replace('just now', 'a moment');
  if (asleep) return b ? `Townsfolk asleep for ${long}, as nobody was watching` : 'Townsfolk asleep, as nobody is watching';
  return b ? `Townsfolk paused for ${long}` : `Townsfolk paused, ${long} so far`;
}

const hm = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' });
const hms = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit', second: '2-digit' });
const dayName = new Intl.DateTimeFormat(undefined, { weekday: 'short' });
const dayDate = new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short' });

// clockText writes a moment, with the day if that isn't today.
export function clockText(time, now = Date.now(), format = hms) {
  const text = format.format(time);
  if (new Date(time).toDateString() === new Date(now).toDateString()) return text;
  return `${(now - time < 6 * 1440 * MINUTE ? dayName : dayDate).format(time)} ${text}`;
}

// agoText says how long ago something was: "40 seconds ago".
export function agoText(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  const say = (n, unit) => `${n} ${unit}${n === 1 ? '' : 's'} ago`;
  if (s < 1) return 'just now';
  if (s < 60) return say(s, 'second');
  if (s < 3600) return say(Math.floor(s / 60), 'minute');
  if (s < 86400) return say(Math.floor(s / 3600), 'hour');
  return say(Math.floor(s / 86400), 'day');
}

const COLOURS = { hand: '#f0605a', undo: '#8fce6f', trouble: '#ffd977' };
const AIR = 12; // room above the bars for the knob
const TEXT = 15; // room below them for the times

export class Timeline {
  // on = {
  //   to(time)     somebody wants to see this moment
  //   step(by)     or a number of changes further
  //   live()       or now
  //   moment()     gives the moment in view, or null for now
  // }
  constructor(root, on) {
    this.root = root;
    this.on = on;
    this.canvas = el('canvas');
    this.tip = el('div', { className: 'when', hidden: true });
    root.append(this.canvas, this.tip);
    this.span = 600; // seconds, or 0 for everything
    this.data = null;
    this.words = new Map(); // record number -> what it did, for the marks
    this.dragging = false;
    this.hover = null;
    this.ahead = 0; // how far the recorder's clock is ahead of ours

    root.addEventListener('pointerdown', (e) => {
      if (e.button || !this.data) return;
      root.setPointerCapture(e.pointerId);
      this.axis = this.current(); // holds still until the slider is let go
      this.dragging = true;
      this.drag(e);
    });
    root.addEventListener('pointermove', (e) => {
      this.hover = this.place(e);
      if (this.dragging) this.drag(e);
      else this.draw();
    });
    root.addEventListener('pointerleave', () => {
      this.hover = null;
      this.draw();
    });
    const drop = () => {
      if (!this.dragging) return;
      this.dragging = false;
      this.refresh();
    };
    root.addEventListener('pointerup', drop);
    root.addEventListener('pointercancel', drop);
    root.addEventListener('keydown', (e) => {
      const steps = { ArrowLeft: -1, ArrowDown: -1, ArrowRight: 1, ArrowUp: 1, PageDown: -10, PageUp: 10 }[e.key];
      if (steps) this.on.step(steps);
      else if (e.key === 'Home' && this.data) this.on.to(this.current().from);
      else if (e.key === 'End' || e.key === 'Escape') this.on.live();
      else return;
      e.preventDefault();
    });
    new ResizeObserver(() => this.draw()).observe(root);
    setInterval(() => document.hidden || this.draw(), 100);
    // Not while nobody is there (see awake.js): that would keep the public demo
    // awake for nobody. It catches up within seconds of somebody coming back.
    setInterval(() => away() || this.refresh(), 4000);
  }

  now() {
    return Date.now() + this.ahead;
  }

  show(span) {
    this.span = span;
    return this.refresh();
  }

  async refresh() {
    if (this.dragging) return;
    const turn = (this.turn = {});
    const keep = this.on.moment()?.time;
    try {
      const res = await fetch(`/api/timeline?span=${this.span}${keep ? `&keep=${Math.floor(keep)}` : ''}`);
      if (!res.ok) return;
      const data = await res.json();
      if (turn !== this.turn || this.dragging) return;
      this.data = data;
      this.ahead = data.to - Date.now();
      this.draw();
    } catch {
      // the recorder is away, which the page says elsewhere
    }
  }

  // add takes in a record from the live stream, so that it is there at once.
  add(r) {
    if (r.kind !== 'change' || r.same || !this.data) return;
    const { bars, marks, step } = this.data;
    if (r.townsfolk) {
      const start = Math.floor(r.time / step) * step;
      if (bars.at(-1)?.[0] === start) bars.at(-1)[1] += r.total;
      else bars.push([start, r.total]);
    } else {
      this.words.set(r.seq, r.text);
      marks.push({ seq: r.seq, time: r.time, rows: r.total, kind: r.undoes || r.restores ? 'undo' : 'hand' });
      this.draw();
    }
  }

  // townsfolk hears that they were paused or went on, and shows it at once.
  townsfolk(state) {
    if (!this.data) return;
    const paused = (this.data.paused ??= []);
    const open = paused.find(([, b]) => !b);
    if (state.paused && !open) paused.push(state.asleep ? [state.since, 0, 1] : [state.since, 0]);
    if (state.paused && open && !state.asleep) open.length = 2; // somebody pressed Pause during a doze
    if (!state.paused && open) open[1] = this.now();
    this.draw();
    this.refresh();
  }

  // current is the stretch of time to show right now. It moves along with the clock.
  current() {
    const { data, span } = this;
    const now = this.now();
    const start = span ? Math.max(data.first, Math.min(now - span * 1000, this.on.moment()?.time ?? now)) : data.first;
    // A pause that was still going on when we asked goes on until the next change.
    const newest = Math.max(data.bars.at(-1)?.[0] ?? 0, data.marks.at(-1)?.time ?? 0);
    const pauses = data.pauses.map(([a, b]) => [a, b === data.to && newest <= a ? now : b]);
    return new Axis(start, now, unfold(pauses, data.paused ?? [], now));
  }

  place(e) {
    const { left, width } = this.root.getBoundingClientRect();
    return Math.min(Math.max((e.clientX - left) / width, 0), 1);
  }

  drag(e) {
    const x = this.place(e);
    if (x > 0.995) this.on.live();
    else this.on.to(this.axis.time(x));
    this.draw();
  }

  draw() {
    const { canvas, root, data } = this;
    const [w, h] = [root.clientWidth, root.clientHeight];
    const k = devicePixelRatio;
    if (canvas.width !== Math.round(w * k) || canvas.height !== Math.round(h * k)) {
      canvas.width = Math.round(w * k);
      canvas.height = Math.round(h * k);
    }
    const g = canvas.getContext('2d');
    g.setTransform(k, 0, 0, k, 0, 0);
    g.clearRect(0, 0, w, h);
    const base = h - TEXT;
    g.fillStyle = '#231a29';
    g.fillRect(0, AIR, w, base - AIR);
    if (!data || !w) return;

    const axis = this.dragging ? this.axis : this.current();
    const moment = this.on.moment();
    const at = moment ? axis.x(moment.time) * w : w;
    const room = base - AIR - 3;

    for (const p of axis.pieces) if (p.pause) drawFold(g, p.x0 * w, (p.x1 - p.x0) * w, AIR, base - AIR);
    // While the townsfolk were paused.
    for (const [a, b] of data.paused ?? []) {
      const end = b || this.now();
      if (end < axis.from || a > axis.to) continue;
      const x0 = Math.round(axis.x(Math.max(a, axis.from)) * w);
      const x1 = Math.round(axis.x(Math.min(end, axis.to)) * w);
      drawPaused(g, x0, Math.max(x1 - x0, 3), AIR, base - AIR);
    }

    // Everyday life is a low hum along the bottom. Whatever somebody did stands out.
    const most = Math.max(8, ...data.bars.map((b) => b[1]));
    g.fillStyle = '#9d83a6';
    for (const [time, rows] of data.bars) {
      if (time + data.step < axis.from || time > axis.to) continue;
      const x0 = axis.x(time) * w;
      const x1 = axis.x(time + data.step) * w;
      const tall = Math.round(room * (0.08 + 0.37 * (Math.log1p(rows) / Math.log1p(most))));
      g.fillRect(x0, base - tall, Math.max(x1 - x0 - (x1 - x0 > 4 ? 1 : 0.35), 1), tall);
    }
    // What hasn't happened yet, seen from the moment in view.
    if (moment) {
      g.fillStyle = 'rgba(35,26,41,.6)';
      g.fillRect(at, AIR, w - at, base - AIR);
    }
    for (const m of data.marks) {
      if (m.time < axis.from || m.time > axis.to) continue;
      const x = Math.round(axis.x(m.time) * w);
      const tall = Math.round(room * Math.min(1, 0.5 + 0.5 * (Math.log1p(m.rows) / Math.log1p(60))));
      const half = m.rows >= BIG ? 2 : 1;
      g.fillStyle = '#231a29';
      g.fillRect(x - half - 1, base - tall - 1, half * 2 + 3, tall + 1);
      g.globalAlpha = x > at + 1 ? 0.85 : 1;
      g.fillStyle = COLOURS[m.kind];
      g.fillRect(x - half, base - tall, half * 2 + 1, tall);
      g.globalAlpha = 1;
    }
    this.drawTimes(g, axis, w, h);
    this.drawKnob(g, Math.min(Math.max(at, 5), w - 5), base, Boolean(moment));
    this.showTip(axis, w);

    const text = moment ? `${clockText(moment.time, this.now())}. ${moment.text ?? ''}` : 'Live';
    if (root.ariaValueText !== text) root.ariaValueText = text;
    root.ariaValueNow = String(Math.round((at / w) * 1000));
  }

  drawTimes(g, axis, w, h) {
    const busy = axis.pieces.find((p) => !p.pause) ?? axis.pieces[0];
    const perPixel = (busy.t1 - busy.t0) / ((busy.x1 - busy.x0) * w);
    const tick = TICKS.find((t) => t / perPixel >= 100) ?? TICKS.at(-1);
    g.font = '12px "Segoe UI", system-ui, sans-serif';
    g.textAlign = 'center';
    g.textBaseline = 'alphabetic';
    let free = 0; // where there is room again
    for (const p of axis.pieces) {
      if (p.pause) continue;
      for (let t = Math.ceil(p.t0 / tick) * tick; t < p.t1; t += tick) {
        const x = axis.x(t) * w;
        const text = clockText(t, this.now(), tick < MINUTE ? hms : hm);
        const half = g.measureText(text).width / 2;
        if (x - half < free || x + half > w) continue;
        free = x + half + 14;
        g.fillStyle = '#6b5573';
        g.fillRect(Math.round(x), h - TEXT, 1, 4);
        g.fillStyle = '#cdbccb';
        g.fillText(text, x, h - 1);
      }
    }
  }

  drawKnob(g, x, base, past) {
    x = Math.round(x);
    const colour = past ? '#ffd977' : '#f0605a';
    const block = (c, dx, y, bw, bh) => {
      g.fillStyle = c;
      g.fillRect(x + dx, y, bw, bh);
    };
    block('#231a29', -2, 8, 5, base - 8);
    block(colour, -1, 8, 3, base - 8);
    block('#231a29', -7, 0, 15, 13);
    block('#231a29', -5, 13, 11, 2);
    block(colour, -5, 2, 11, 9);
    block(colour, -3, 11, 7, 2);
    block('#3a2b38', -2, 5, 1, 4); // grip
    block('#3a2b38', 0, 5, 1, 4);
    block('#3a2b38', 2, 5, 1, 4);
  }

  // showTip tells what is under the pointer, so that a spike can be told from another
  // before going there.
  showTip(axis, w) {
    const { tip, hover } = this;
    tip.hidden = hover === null || this.dragging;
    if (tip.hidden) return;
    const pixels = (m) => Math.abs(axis.x(m.time) - hover) * w;
    const near = this.data.marks.filter((m) => m.time >= axis.from && pixels(m) < 6).sort((a, b) => pixels(a) - pixels(b))[0];
    const time = near ? near.time : axis.time(hover);
    const lines = [clockText(time, this.now())];
    if (near) lines.push(this.wordsFor(near.seq));
    lines.push(pausedAt(this.data.paused ?? [], time, this.now()));
    const text = lines.filter(Boolean).join('\n');
    if (tip.dataset.text !== text) {
      tip.dataset.text = text;
      tip.replaceChildren(...lines.filter(Boolean).map((l, i) => el(i ? 'div' : 'b', { textContent: l })));
    }
    const half = tip.offsetWidth / 2;
    tip.style.left = `${Math.min(Math.max((near ? axis.x(near.time) : hover) * w, half), w - half)}px`;
  }

  wordsFor(seq) {
    if (!this.words.has(seq)) {
      this.words.set(seq, '');
      fetch(`/api/history?before=${seq + 1}&limit=1`).then((r) => r.json()).then(([r]) => this.words.set(seq, r?.text ?? '')).catch(() => this.words.delete(seq));
    }
    return this.words.get(seq);
  }
}

// drawPaused shades the time in which the townsfolk were paused: cool stripes, with
// a pause sign where it begins if there is room.
function drawPaused(g, x, w, y, h) {
  g.save();
  g.beginPath();
  g.rect(x, y, w, h);
  g.clip();
  g.fillStyle = 'rgba(120, 160, 214, .2)';
  g.fillRect(x, y, w, h);
  g.fillStyle = 'rgba(150, 186, 232, .3)';
  for (let i = -h; i < w; i += 6) {
    for (let j = 0; j < h; j += 2) g.fillRect(x + i + j, y + h - j - 2, 2, 2);
  }
  g.restore();
  g.fillStyle = '#8fb4e6';
  g.fillRect(x, y, w, 2);
  if (w >= 14) {
    g.fillStyle = '#231a29';
    g.fillRect(x + 3, y + 4, 9, 9);
    g.fillStyle = '#bcd4f2';
    g.fillRect(x + 5, y + 6, 2, 5);
    g.fillRect(x + 8, y + 6, 2, 5);
  }
}

// drawFold shows that time is missing here: the strip is torn.
function drawFold(g, x, w, y, h) {
  g.fillStyle = '#33273a';
  g.fillRect(x, y, w, h);
  g.fillStyle = '#6b5573';
  const middle = Math.round(x + w / 2);
  for (let i = 0; i < h; i += 2) g.fillRect(middle + [0, 1, 2, 1][(i / 2) % 4] - 1, y + i, 2, 2);
}
