// What travels the diagram on the architecture page, and when. Everything here comes
// from the recorder's live stream: records that reached the history files, and
// signals about requests on their way to Postgres. There is no canned loop: when
// nothing happens, nothing moves, and the page says so.
//
// This file only decides. architecture.js draws. Times are in milliseconds and come
// from outside, so the tests can run without a clock.

// The stops of each journey, by the ids of the blocks on the page (b-<stop>).
export const ROUTES = {
  // Ordinary life: the townsfolk write SQL, Postgres commits, the change feed reads
  // it, it goes on disk, and the live stream takes it to every open page.
  townsfolk: ['townsfolk', 'postgres', 'feed', 'history', 'stream', 'page'],
  // The same from psql, or from the disaster buttons.
  hand: ['you', 'postgres', 'feed', 'history', 'stream', 'page'],
  // An undo's own record comes back like any other change.
  back: ['postgres', 'feed', 'history', 'stream', 'page'],
  // Anything else the recorder notes down, such as the start of recording.
  note: ['postgres', 'feed', 'history', 'stream', 'page'],
  // An undo or a restore leaves the page for Postgres.
  undo: ['page', 'undo', 'postgres'],
  // The slider asks for a past moment, which is built from the history files alone.
  rewind: ['history', 'rewind', 'page'],
};

export const GAP = 450; // least time between two dots setting off on the same road
export const QUEUE = 6; // dots waiting to set off on one road, before more are only counted
export const QUIET = 6000; // nothing moving for this long counts as waiting
const REWIND_EVERY = 700; // dragging asks many times a second; one dot stands for them all
const FORGET = 60_000; // an undo with no news for this long is let go

// kindOf says which journey a record makes.
export function kindOf(record) {
  if (record.kind !== 'change') return 'note';
  if (record.undoes || record.restores) return 'back';
  return record.townsfolk ? 'townsfolk' : 'hand';
}

export class Flow {
  // on = {
  //   said(stop, text)  something to show on a block
  // }
  constructor(on = {}) {
    this.on = { said() {}, ...on };
    this.waiting = []; // dots that haven't set off yet: { kind, route, ... , at }
    this.moving = new Set(); // dots on their way
    this.started = {}; // when a dot last set off, by road
    this.outgoing = []; // undos that left the page and haven't come back yet
    this.skipped = 0; // dots that were only counted, because too many came at once
    this.lastRewind = -Infinity;
    this.lastMoved = -Infinity;
    this.ids = 0;
  }

  // record takes a record from the stream.
  record(record, now) {
    const kind = kindOf(record);
    const dot = { kind, record, text: record.text, time: record.time };
    this.lastMoved = now;
    if (kind === 'back') {
      // It waits for its undo to reach Postgres, so nothing seems to come back
      // before it was sent.
      const out = this.outgoing.find((o) => !o.record);
      if (out) {
        out.record = dot;
        if (out.arrived) this.release(out, now);
        return;
      }
    }
    this.queue(dot, now);
  }

  // signal takes a signal from the stream: { kind, seq, done, changed, text }.
  signal(s, now) {
    if (s.kind === 'rewind') {
      this.on.said('rewind', s.text ? `Rebuilt the town as it was after: ${s.text}` : 'Rebuilt a past moment');
      if (now - this.lastRewind < REWIND_EVERY) return;
      this.lastRewind = now;
      this.lastMoved = now;
      this.queue({ kind: 'rewind', text: s.text }, now);
      return;
    }
    if (s.kind !== 'undo' && s.kind !== 'restore') return;
    this.lastMoved = now;
    if (!s.done) {
      const dot = { kind: 'undo', how: s.kind, seq: s.seq, since: now };
      this.outgoing.push(dot);
      this.on.said('undo', s.kind === 'undo' ? `Taking back record ${s.seq}` : 'Putting something back as it was');
      this.queue(dot, now);
      return;
    }
    const out = this.outgoing.find((o) => o.how === s.kind && o.seq === s.seq && !o.result);
    // How it went is told when the dot gets to Postgres, not before.
    if (!out || out.arrived) this.on.said('undo', s.text);
    if (!out) return;
    out.result = s;
    // Nothing was put back, so no record will come back for it.
    if (!s.changed && out.arrived && !out.record) this.drop(out);
  }

  queue(dot, now) {
    const route = ROUTES[dot.kind];
    const road = route.slice(0, 2).join('>');
    const lined = this.waiting.filter((d) => d.road === road);
    // Undos are few and something waits for each, so they are never only counted.
    if (lined.length >= QUEUE && dot.kind !== 'undo') {
      this.skipped += 1;
      return;
    }
    const at = Math.max(now, (lined.at(-1)?.at ?? this.started[road] ?? -Infinity) + GAP);
    dot.id = this.ids += 1; // an undo in the outgoing list is known by it
    this.waiting.push({ ...dot, route, road, at });
  }

  // due hands out the dots that set off now.
  due(now) {
    const out = this.waiting.filter((d) => d.at <= now);
    if (!out.length) return out;
    this.waiting = this.waiting.filter((d) => d.at > now);
    for (const d of out) {
      this.started[d.road] = Math.max(this.started[d.road] ?? -Infinity, d.at);
      this.moving.add(d.id);
    }
    this.lastMoved = now;
    return out;
  }

  // arrived is told when a dot has reached its last stop.
  arrived(dot, now) {
    this.moving.delete(dot.id);
    this.lastMoved = now;
    if (dot.kind !== 'undo') return;
    const out = this.outgoing.find((o) => o.id === dot.id);
    if (!out) return;
    out.arrived = true;
    if (out.result) this.on.said('undo', out.result.text);
    if (out.record) this.release(out, now);
    else if (out.result && !out.result.changed) this.drop(out);
  }

  release(out, now) {
    this.drop(out);
    this.queue(out.record, now);
  }

  drop(out) {
    this.outgoing = this.outgoing.filter((o) => o !== out);
  }

  // state says what the page should say about the flow: 'moving', 'waiting',
  // 'dozing' or 'lost'. link is how the page's live stream is: 'open', 'dozing'
  // (the recorder said bye because nobody was looking, and no new stream is open
  // yet) or 'lost'. forget() is folded in, so calling this now and then keeps
  // things tidy.
  state(now, link = 'open') {
    this.outgoing = this.outgoing.filter((o) => now - o.since < FORGET);
    if (link === 'dozing') return 'dozing';
    if (link !== 'open') return 'lost';
    if (this.moving.size || this.waiting.length || this.outgoing.some((o) => !o.arrived)) return 'moving';
    return now - this.lastMoved > QUIET ? 'waiting' : 'moving';
  }
}

// waitingText puts the waiting into words. paused is the townsfolk's state, if
// known. open is public mode: visitors there can't reach psql, so it isn't offered.
export function waitingText(quietFor, paused, open = false) {
  const how = quietFor < 60_000 ? `${Math.max(1, Math.round(quietFor / 1000))} seconds` : quietFor < 120_000 ? 'a minute' : `${Math.floor(quietFor / 60_000)} minutes`;
  const first = Number.isFinite(quietFor) ? `Waiting for changes. Nothing has reached the history for ${how}.` : 'Waiting for changes. Nothing has reached the history since this page opened.';
  let then;
  if (paused) {
    then = open
      ? 'The townsfolk are paused. Press a disaster or Undo on the town page, and watch it travel.'
      : 'The townsfolk are paused. Press a disaster or Undo on the town page, or change something in psql, and watch it travel.';
  } else {
    then = open
      ? 'The townsfolk are quiet for a moment. Anything you do on the town page shows up here.'
      : 'The townsfolk are quiet for a moment. Anything you change, on the town page or in psql, shows up here.';
  }
  return [first, then];
}

// quietNews is what the words under the diagram say while nothing is travelling,
// as [first, then], for the states 'lost', 'dozing' and 'waiting' (see Flow.state).
export function quietNews(state, { quietFor = Infinity, paused = false, open = false } = {}) {
  if (state === 'lost') return ['Lost the recorder. Trying again.', 'Nothing can travel until it is back. Is it still running?'];
  if (state === 'dozing') return ['Dozing. Nobody was watching, so the live stream was closed.', 'Move the mouse, press a key or touch the page, and the changes travel again.'];
  return waitingText(quietFor, paused, open);
}

// youNote is the note on the "You" sign: how a visitor can change the town. In
// public mode there is no psql for them.
export function youNote(open = false) {
  return open
    ? "The disaster buttons on the town page. Anything the townsfolk didn't sign gets the undo bar."
    : "psql, or the disaster buttons. Anything the townsfolk didn't sign gets the undo bar.";
}

// fitScale says how much to shrink a diagram that needs natural pixels to fit into
// available ones: not at all if it fits, never below floor (half by default: smaller
// can't be read even when zoomed by hand, so it scrolls instead), and not at all
// before there is a size.
export function fitScale(available, natural, floor = 0.5) {
  if (!(available > 0) || available >= natural) return 1;
  return Math.max(floor, Math.floor((available / natural) * 1000) / 1000);
}

// A short window shrinks the diagram only this far. Below it the page scrolls down,
// because tiny words are worse than scrolling.
export const HEIGHT_FLOOR = 0.7;

// fitDiagram says how to show a diagram that is width x height at full size in a
// room of roomW x roomH, so that it and the news under it fit in a laptop window:
// scale, the smaller of what the width and the height allow; dx, how far to move it
// right so it stays in the middle once shrunk (it shrinks towards its left edge, and
// was centred at full size); and scrolls, whether it is still too wide for the room.
export function fitDiagram({ roomW, roomH, width, height }) {
  const scale = Math.min(fitScale(roomW, width), fitScale(roomH, height, HEIGHT_FLOOR));
  const left = Math.max(0, (roomW - width) / 2);
  const dx = Math.max(0, (roomW - width * scale) / 2) - left;
  return { scale, dx: Math.round(dx), scrolls: roomW > 0 && width * scale > roomW + 0.5 };
}

// A change the visitor made (in psql, with a disaster button, or by pressing Undo)
// keeps the words under the diagram until its dot has arrived, and for HOLD after,
// so that the townsfolk's ordinary life doesn't talk over it.
export const HOLD = 2500;
const MINE = new Set(['hand', 'undo', 'back', 'rewind']);
const LET_GO = 30_000; // a dot of theirs that never arrives holds the news no longer than this

export class Headline {
  constructor() {
    this.dot = null; // the dot whose news is showing
    this.told = 0; // when it was told
    this.done = null; // when it arrived, or null
  }

  // offer is told each dot as it sets off, and says whether to put it into words.
  offer(dot, now) {
    const held = this.dot && MINE.has(this.dot.kind) && (this.done === null ? now - this.told < LET_GO : now - this.done < HOLD);
    if (held && !MINE.has(dot.kind)) return false;
    this.dot = dot;
    this.told = now;
    this.done = null;
    return true;
  }

  // arrived is told each dot that reaches its last stop.
  arrived(dot, now) {
    if (this.dot && dot.id === this.dot.id && this.done === null) this.done = now;
  }
}
