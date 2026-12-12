// The list of everything that happened, newest first. New records are added at the
// top as they arrive. Older ones are fetched when the list is scrolled down.
import * as art from './sprites.js';

const PAGE = 50;
const KEEP = 150; // entries kept in the page while the list is at the top
const BIG = 5; // rows touched before an entry stands out

// el makes an element. Text always goes in as text, never as HTML, because any of
// it may have been typed by somebody in psql.
export function el(tag, props = {}, ...children) {
  const { dataset, ...rest } = props;
  const e = Object.assign(document.createElement(tag), rest);
  Object.assign(e.dataset, dataset);
  e.append(...children);
  return e;
}

const clock = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit', second: '2-digit' });
const full = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'medium' });

export class Feed {
  // point(table, row) is called when an entry is pointed at.
  constructor(list, point) {
    this.list = list;
    this.point = point;
    this.min = 0;
    this.oldest = 0; // record number of the last entry, or 0 if there is none
    this.done = false; // true once the very first record is shown
    list.addEventListener('scroll', () => this.fill());
  }

  // reset starts the list afresh, with only transactions of at least min rows.
  async reset(min = this.min) {
    this.min = min;
    this.oldest = 0;
    this.done = false;
    this.turn = {}; // answers to older questions no longer count
    this.busy = false;
    this.list.replaceChildren();
    this.list.scrollTop = 0;
    await this.fill();
  }

  // fill fetches older entries until there is something to scroll to.
  async fill() {
    const { list, turn } = this;
    if (this.busy || this.done || list.scrollTop + list.clientHeight < list.scrollHeight - 300) return;
    this.busy = true;
    try {
      const res = await fetch(`/api/history?limit=${PAGE}&before=${this.oldest}&min=${this.min}`);
      const records = await res.json();
      if (turn !== this.turn) return;
      for (const r of records) {
        if (this.oldest && r.seq >= this.oldest) continue;
        this.oldest = r.seq;
        list.append(this.entry(r));
      }
      this.done = records.length < PAGE;
      if (!list.children.length) list.append(el('li', { className: 'empty', textContent: this.min ? 'Nothing big has happened yet.' : 'Nothing has happened yet.' }));
    } catch (err) {
      console.warn('older changes could not be loaded', err);
    } finally {
      if (turn === this.turn) this.busy = false;
    }
  }

  add(record) {
    const { list } = this;
    const newest = Number(list.firstElementChild?.dataset.seq ?? 0);
    if (record.seq <= newest || (this.min && record.total < this.min)) return;
    list.querySelector('.empty')?.remove();
    const li = this.entry(record);
    // Slide in, unless so much is happening that it would only be a blur.
    const now = performance.now();
    if (now - (this.lastAdded ?? 0) > 150) li.classList.add('fresh');
    this.lastAdded = now;
    list.prepend(li);
    if (!this.oldest) this.oldest = record.seq;
    // Keep the page light, but never pull away what somebody is reading.
    if (list.scrollTop < 40) {
      while (list.children.length > KEEP) {
        list.lastElementChild.remove();
        this.oldest = Number(list.lastElementChild.dataset.seq);
        this.done = false;
      }
    }
  }

  entry(r) {
    const li = el('li', { className: 'entry', dataset: { seq: r.seq } });
    if (r.kind !== 'change') li.classList.add('special');
    else if (r.total >= BIG) li.classList.add('big');
    const button = el('button', { type: 'button', ariaExpanded: 'false' },
      icon(r),
      el('span', { className: 'text', textContent: r.text }),
      el('time', { dateTime: new Date(r.time).toISOString(), title: full.format(r.time), textContent: clock.format(r.time) }));
    button.addEventListener('click', () => {
      const open = li.querySelector('.details');
      if (open) open.remove();
      else li.append(details(r));
      button.ariaExpanded = String(!open);
    });
    button.addEventListener('pointerenter', () => {
      for (const c of (r.changes ?? []).slice(0, 40)) if (c.new ?? c.old) this.point(c.table, c.new ?? c.old);
    });
    li.append(button);
    return li;
  }
}

// details shows the rows themselves, and where the record is kept.
function details(r) {
  const box = el('div', { className: 'details' });
  if (r.changes?.length) {
    const ul = el('ul');
    for (const c of r.changes) ul.append(el('li', {}, ...change(c, r)));
    const more = r.counts.reduce((n, c) => n + (c.op === 'truncate' ? 1 : c.n), 0) - r.changes.length;
    if (more > 0 && !r.counts.some((c) => c.op === 'truncate')) ul.append(el('li', { textContent: `and ${more} more` }));
    box.append(ul);
  }
  const where = r.xid ? `Record ${r.seq}, transaction ${r.xid}, at ${r.lsn} in Postgres's log` : `Record ${r.seq}, at ${r.lsn} in Postgres's log`;
  box.append(el('p', { className: 'where', textContent: where }));
  return box;
}

function change(c, r) {
  const op = el('span', { className: `op op-${c.op}`, textContent: c.op });
  if (c.op === 'truncate') {
    const n = r.counts.find((x) => x.table === c.table && x.op === 'truncate')?.n ?? 0;
    return [op, ` ${c.table}, which held ${n} ${n === 1 ? 'row' : 'rows'}`];
  }
  const out = [op, ` ${c.table}`];
  const value = (v) => (v === null ? 'NULL' : v === '' ? "''" : v);
  for (const [col, v] of Object.entries(c.new ?? c.old)) {
    const was = c.old?.[col];
    const isKey = col === 'id';
    if (c.op === 'update' && was === v && !isKey) continue;
    out.push(' ', el('span', { className: 'col', textContent: `${col} ` }));
    if (c.op === 'update' && was !== v) out.push(el('s', { textContent: value(was) }), ' ');
    out.push(value(v));
  }
  return out;
}

function icon(r) {
  const [c, g] = art.canvas(15, 15);
  c.style.width = c.style.height = '30px';
  const first = r.changes?.[0];
  const row = first?.new ?? first?.old ?? {};
  const place = (img) => g.drawImage(img, Math.round((15 - img.width) / 2), 15 - img.height);
  if (r.kind !== 'change') place(art.flagIcon());
  else if (first?.op === 'truncate') place(art.boomIcon());
  else if (first?.table === 'people') place(art.person(row, 0, false));
  else if (first?.table === 'trees') g.drawImage(art.tree(row.kind, 1, 0), -6, -21);
  else if (first?.table === 'shops') place(art.signIcon(row.trade));
  else if (first?.table === 'buildings') place(art.houseIcon(row));
  else place(art.boomIcon());
  return c;
}
