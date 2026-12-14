// "What happened to this": one row of the town, every change to it, and the ways to
// put it back. It takes the place of the list on the right.
import { columnsThatDiffer, keyOf, rowQuery, touches } from './data.js';
import { el } from './feed.js';
import * as art from './sprites.js';
import { clockText } from './timeline.js';

// undoneIn works out which changes are undone, from a list with the newest first. It
// returns a Map from record number to "yes", or "partly" if something is still missing.
export function undoneIn(changes) {
  const undone = new Map();
  for (const { seq, undoes, partly } of changes) {
    if (undoes && undone.get(seq) !== 'yes' && !undone.has(undoes)) undone.set(undoes, partly ? 'partly' : 'yes');
  }
  return undone;
}

// where tells how a row was just after a record: "there", "gone", "not yet", or
// "unknown" if that is further back than the list goes (complete is false).
export function where(changes, seq, complete) {
  const last = changes.find((c) => c.seq <= seq && c.kind !== 'stopped');
  if (last) return last.new ? 'there' : 'gone';
  return complete ? 'not yet' : 'unknown';
}

const value = (v) => (v === null || v === undefined ? 'NULL' : v === '' ? "''" : readable(v));
const cap = (s) => (s ? s[0].toUpperCase() + s.slice(1) : '');

// readable shortens a timestamp as Postgres writes it to the minute, so that
// "2011-03-17 16:14:29.187802+00" reads "2011-03-17 16:14 UTC". Anything else stays.
export function readable(v) {
  const m = /^(\d{4}-\d\d-\d\d \d\d:\d\d):\d\d(?:\.\d+)?([+-]\d\d(?::\d\d)?)?$/.exec(v);
  if (!m) return v;
  return m[2] === undefined ? m[1] : `${m[1]} ${m[2] === '+00' ? 'UTC' : m[2]}`;
}

// shown writes one value, with a dab of paint if it's a colour and a name if it is
// the number of a building.
function shown(col, v, nameOf) {
  const colour = art.colourOf(col, v);
  const name = /^(home|building)_id$/.test(col) && v ? nameOf(v) : '';
  const out = el('span');
  if (colour) {
    const dab = el('i', { className: 'dab' });
    dab.style.background = colour;
    out.append(dab);
  }
  out.append(name ? `${name} (${v})` : value(v));
  if (typeof v === 'string' && readable(v) !== v) out.title = v; // the whole value, when pointed at
  return out;
}

const line = (col, ...values) => el('div', {}, el('dt', { textContent: col }), el('dd', {}, ...values));

// differences lists columns with their old and new values.
const differences = (old, now, cols, nameOf) =>
  el('dl', { className: 'cols' }, ...cols.map((col) =>
    line(col, el('s', {}, shown(col, old[col], nameOf)), el('span', { className: 'to', textContent: ' → ' }), shown(col, now[col], nameOf))));

const contents = (row, nameOf, gone) =>
  el('dl', { className: gone ? 'cols all gone' : 'cols all' }, ...Object.keys(row).map((col) => line(col, shown(col, row[col], nameOf))));

const KINDS = { buildings: 'building', people: 'person', trees: 'tree', shops: 'shop', roads: 'road tile' };

export class Story {
  // on = {
  //   tables()               the live town
  //   view()                 the town in the picture
  //   moment()               the moment in view, or null for now
  //   select(table, row)     mark this row in the picture, or nothing
  //   go(seq)                show the town just after a record
  //   undo(change, query)    take back what a change did to this row
  //   restore(seq, query)    put this row back as it was after a record
  //   closed()
  // }
  constructor(root, on) {
    this.root = root;
    this.on = on;
    this.row = null; // as we last knew it
    this.changes = []; // newest first
    this.next = ''; // the query for older ones, if there are any
    const part = (name) => root.querySelector(`.${name}`);
    [this.title, this.portrait, this.facts, this.then, this.list] = ['story-name', 'portrait', 'facts', 'story-then', 'story-list'].map(part);
    part('story-back').addEventListener('click', () => this.close());
    this.list.addEventListener('scroll', () => {
      if (this.next && this.list.scrollTop + this.list.clientHeight > this.list.scrollHeight - 300) this.older();
    });
  }

  get open() {
    return this.row !== null;
  }

  show(table, row) {
    const same = this.open && this.table === table && keyOf(table, this.row) === keyOf(table, row);
    [this.table, this.row] = [table, row];
    this.on.select(table, row);
    if (same) return this.draw();
    this.changes = [];
    this.next = '';
    this.newest = 0;
    this.loaded = false;
    this.problem = '';
    // What was drawn before was about something else.
    this.drawn = this.said = this.looks = this.offered = '';
    this.list.replaceChildren();
    this.draw();
    return this.load();
  }

  close() {
    if (!this.open) return;
    this.row = null;
    this.turn = {};
    this.on.select();
    this.on.closed();
  }

  // hear takes in a record from the live stream.
  hear(record) {
    if (!this.open) return;
    const { table } = this;
    const key = keyOf(table, this.row);
    if (!touches(record, table, this.row)) {
      this.drawHead(); // its shop or somebody who lives there may have changed
      return;
    }
    const last = record.changes.findLast((c) => c.table === table && c.new && ((c.old && keyOf(table, c.old) === key) || keyOf(table, c.new) === key));
    if (last) this.row = last.new; // also when it got another key
    this.refresh();
  }

  // refresh asks again. With many changes a second, once in a while is enough.
  refresh() {
    if (!this.open || this.waiting) return;
    this.waiting = setTimeout(() => {
      this.waiting = 0;
      if (this.open) this.load();
    }, 120);
  }

  async load() {
    const turn = (this.turn = {}); // answers to older questions no longer count
    const answer = await this.ask(rowQuery(this.table, this.row));
    if (turn !== this.turn) return;
    if (answer) {
      // Keep what was loaded before, as long as the two parts meet.
      const meet = answer.next ? this.changes.findIndex((c) => c.seq === answer.changes.at(-1).seq) : -1;
      if (meet >= 0) this.changes = [...answer.changes, ...this.changes.slice(meet + 1)];
      else [this.changes, this.next] = [answer.changes, answer.next ?? ''];
      this.loaded = true;
    }
    this.draw();
  }

  async older() {
    if (this.fetching) return;
    this.fetching = true;
    const { next } = this;
    const answer = await this.ask(next);
    this.fetching = false;
    if (next !== this.next || !answer) return; // it's about something else by now
    this.changes = [...this.changes, ...answer.changes];
    this.next = answer.next ?? '';
    this.draw();
  }

  async ask(query) {
    try {
      const res = await fetch(`/api/row?${query}`);
      if (!res.ok) throw new Error((await res.text()).trim());
      this.problem = '';
      return await res.json();
    } catch (err) {
      this.problem = err instanceof TypeError ? "The recorder doesn't answer. Is it still running?" : err.message;
      return null;
    }
  }

  find(tables) {
    return tables[this.table]?.get(keyOf(this.table, this.row));
  }

  nameOf(id) {
    return (this.on.tables().buildings?.get(id) ?? this.on.view().buildings?.get(id))?.name ?? '';
  }

  draw() {
    if (!this.open) return;
    this.drawHead();
    this.drawList();
  }

  // --- The thing itself, and how it was at the moment in view ---

  drawHead() {
    const { table } = this;
    const moment = this.on.moment();
    const now = this.find(this.on.tables());
    const seen = moment ? this.find(this.on.view()) : now;
    const row = seen ?? now ?? this.row;
    this.title.textContent = row.name ?? (row.kind ? `${cap(row.kind)}${row.kind.endsWith('tree') ? '' : ' tree'}` : `${cap(KINDS[table] ?? table)} ${keyOf(table, row)}`);
    const shop = table === 'buildings' ? [...(this.on.view().shops?.values() ?? [])].find((s) => s.building_id === row.id) : undefined;
    this.drawPortrait(row, shop, !seen);
    this.drawFacts(row, shop, seen);
    this.drawThen(moment, seen, now);
  }

  drawPortrait(row, shop, gone) {
    const looks = JSON.stringify([row, shop, gone]);
    if (looks === this.looks) return;
    this.looks = looks;
    const { width: w, height: h } = this.portrait;
    const g = this.portrait.getContext('2d');
    g.imageSmoothingEnabled = false;
    g.fillStyle = '#a9d3dd';
    g.fillRect(0, 0, w, h);
    g.fillStyle = '#86b760';
    g.fillRect(0, h - 18, w, 18);
    g.fillStyle = '#74a552';
    for (let i = 0; i < 26; i++) g.fillRect(Math.floor(art.hash(i, 5) * w), h - 17 + Math.floor(art.hash(i, 6) * 16), 2, 1);
    const [image, k] = {
      buildings: () => [art.building(row, shop).image, 1],
      people: () => [art.person(row, 0, false), 3],
      trees: () => [art.tree(row.kind, row.size, Math.floor(art.hash(row.id, 61) * 4)), 2],
      shops: () => [art.signIcon(row.trade), 3],
    }[this.table]?.() ?? [];
    if (!image) return;
    const ground = h - 7;
    if (!gone) {
      g.fillStyle = 'rgba(40,52,62,.25)';
      g.fillRect(Math.round(w / 2 - image.width * k * 0.3), ground - 1, Math.round(image.width * k * 0.64), 3);
    }
    g.globalAlpha = gone ? 0.35 : 1;
    g.drawImage(image, Math.round((w - image.width * k) / 2), ground - image.height * k + 1, image.width * k, image.height * k);
    g.globalAlpha = 1;
  }

  drawFacts(row, shop, seen) {
    const view = this.on.view();
    const link = (table, other) => {
      const b = el('button', { type: 'button', className: 'link', textContent: other.name, title: 'What happened to this' });
      b.addEventListener('click', () => this.show(table, other));
      return b;
    };
    const lines = [];
    if (!seen) lines.push([this.on.moment() ? 'Not in town at that moment.' : 'Not in town any more.']);
    else if (this.table === 'buildings') {
      if (row.kind !== 'townhall') lines.push([`${cap(row.kind)}${row.floors > 1 ? `, ${row.floors} floors` : ''}`]);
      if (shop) lines.push(['Shop: ', link('shops', shop)]);
      const who = [...(view.people?.values() ?? [])].filter((p) => p.home_id === row.id);
      const some = who.slice(0, 4).flatMap((p, i) => [i ? ', ' : '', link('people', p)]);
      if (who.length) lines.push(['Home of ', ...some, who.length > 4 ? ` and ${who.length - 4} more` : '']);
      else if (!['townhall', 'windmill'].includes(row.kind)) lines.push(['Nobody lives here.']);
    } else if (this.table === 'people') {
      const home = view.buildings?.get(row.home_id);
      lines.push([`Feeling ${value(row.mood)}`], home ? ['Lives at ', link('buildings', home)] : ['Has no home']);
    } else if (this.table === 'shops') {
      const at = view.buildings?.get(row.building_id);
      lines.push([row.is_open === 't' ? `Open, with ${value(row.special)} today` : 'Closed for now']);
      if (at) lines.push(['At ', link('buildings', at)]);
    } else if (this.table === 'trees') lines.push([`Size ${row.size} of 3`]);
    // Leave the links alone while nothing changes, or they couldn't be clicked.
    const said = JSON.stringify([shop?.id, lines.map((l) => l.map((x) => x.textContent ?? x))]);
    if (said === this.said) return;
    this.said = said;
    this.facts.replaceChildren(...lines.map((l) => el('p', {}, ...l)));
  }

  // drawThen offers to put the row back as it was at the moment in view.
  drawThen(moment, seen, now) {
    const { then, table } = this;
    then.hidden = !moment;
    if (!moment) return;
    const state = seen ? 'there' : this.loaded ? where(this.changes, moment.seq, !this.next) : 'unknown';
    const offered = JSON.stringify([moment.seq, state, seen, now]);
    if (offered === this.offered) return; // the button must hold still to be clicked
    this.offered = offered;
    const time = clockText(moment.time);
    const say = (text) => el('p', { textContent: text });
    if (!seen) {
      const what = { gone: `It was already gone at ${time}.`, 'not yet': `It wasn't there yet at ${time}.` }[state] ?? `It wasn't there at ${time}.`;
      then.replaceChildren(say(`${what} To put it back, pick a moment when it was there.`));
      return;
    }
    const cols = now ? columnsThatDiffer(now, seen) : [];
    if (now && !cols.length) {
      then.replaceChildren(say(`It's still just as it was at ${time}.`));
      return;
    }
    const button = el('button', { type: 'button', className: 'put-back', title: 'This changes the live database. You can undo it.' }, art.undoIcon(), el('span', { textContent: 'Put it back as it was then' }));
    button.addEventListener('click', () => this.on.restore(moment.seq, rowQuery(table, seen)));
    then.replaceChildren(say(now ? 'What that would change today:' : `It was there at ${time}, and it's gone now.`), now ? differences(now, seen, cols, (id) => this.nameOf(id)) : '', button);
  }

  // --- The changes ---

  drawList() {
    const { list, changes } = this;
    const moment = this.on.moment();
    const undone = undoneIn(changes);
    const here = moment ? (changes.find((c) => c.seq <= moment.seq)?.seq ?? 0) : 0;
    const drawn = JSON.stringify([changes.map((c) => [c.seq, undone.get(c.seq)]), here, Boolean(moment), this.problem, this.loaded]);
    if (drawn === this.drawn) return;
    this.drawn = drawn;
    const [top, height, known] = [list.scrollTop, list.scrollHeight, this.newest];
    const items = changes.map((c) => {
      const li = this.entry(c, undone.get(c.seq));
      if (moment && c.seq > moment.seq) li.classList.add('later');
      if (c.seq === here) li.classList.add('here');
      if (known && c.seq > known) li.classList.add('fresh');
      return li;
    });
    if (this.problem) items.unshift(el('li', { className: 'empty', textContent: this.problem }));
    else if (!changes.length) items.push(el('li', { className: 'empty', textContent: this.loaded ? 'Nothing on record.' : 'Looking it up' }));
    list.replaceChildren(...items);
    this.newest = changes[0]?.seq ?? 0;
    // Whoever has scrolled down is reading, so new changes at the top don't push that away.
    const pushed = known && this.newest > known && top > 40 ? list.scrollHeight - height : 0;
    list.scrollTop = top + pushed;
    // Back to now from the past, such as after putting something back: the news is at the top.
    if (!moment && this.here) list.scrollTop = 0;
    if (here && here !== this.here) list.querySelector('.here')?.scrollIntoView({ block: 'nearest' });
    this.here = here;
  }

  entry(c, undone) {
    const nameOf = (id) => this.nameOf(id);
    const li = el('li', { className: 'change' });
    if (c.undoes || c.restores) li.classList.add('undoing');
    else if (c.kind === 'change' && !c.townsfolk) li.classList.add('by-hand');
    const time = el('button', { type: 'button', className: 'link when-link', textContent: clockText(c.time), title: 'See the town just after this' });
    time.addEventListener('click', () => this.on.go(c.seq));
    const words = c.kind !== 'start' ? c.text : c.gap ? 'Changed while nobody was recording' : 'Here when recording began';
    const badge = undone ? el('span', { className: 'badge', textContent: undone === 'yes' ? 'Undone' : 'Partly undone' }) : '';
    li.append(el('div', { className: 'change-head' }, el('b', {}, words, badge), time));
    if (c.old && c.new) li.append(differences(c.old, c.new, columnsThatDiffer(c.old, c.new), nameOf));
    else if (c.new ?? c.old) li.append(contents(c.new ?? c.old, nameOf, !c.new));
    if (c.restores && !c.restores.row) li.append(el('p', { className: 'aside', textContent: `Put back from ${clockText(c.restores.time)}.` }));
    if (c.kind !== 'change') return li;

    const foot = el('div', { className: 'change-foot' });
    if (undone !== 'yes') {
      const undo = el('button', { type: 'button', className: 'undo-entry', textContent: 'Undo', title: 'Take back this one change and keep everything since' });
      undo.addEventListener('click', () => this.on.undo(c, rowQuery(this.table, c.new ?? c.old)));
      foot.append(undo);
    }
    // Leave no doubt about how much the button does.
    if (c.others) {
      const many = c.others === 1 ? 'one other change' : `${c.others.toLocaleString()} other changes`;
      const rest = undone === 'yes' ? '' : c.old && c.new ? ' This button is only for this one.' : ' This button is for this one and what belongs to it.';
      foot.append(el('p', { className: 'aside', textContent: `Came with ${many}.${rest}` }));
    }
    if (foot.children.length) li.append(foot);
    return li;
  }
}
