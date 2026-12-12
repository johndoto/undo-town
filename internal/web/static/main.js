import { applyRecord, connect } from './data.js';
import { el, Feed } from './feed.js';
import { Oops, strike } from './oops.js';
import { atHour, Scene } from './scene.js';
import { drawLogo } from './sprites.js';

const $ = (id) => document.getElementById(id);

drawLogo($('logo'));
const scene = new Scene($('town'), await (await fetch('/town.map')).text());
// ?hour=12 keeps the sun where it is, which is handy for pictures.
const hour = new URLSearchParams(location.search).get('hour');
if (hour !== null) scene.clock = () => atHour(Number(hour) || 0);
const oops = new Oops($('oops'));
const feed = new Feed($('feed'), { point: (table, row) => scene.point(table, row), undo: (seq) => oops.undo(seq) });
let tables = {};
let opened = false;

connect({
  async load(fresh, seq) {
    tables = fresh;
    scene.show(tables, !opened || document.hidden);
    opened ||= seq > 0;
    $('waiting').hidden = seq > 0;
    await feed.reset();
    await offerLatest();
  },
  record(record) {
    // A hidden tab draws no frames, so don't line up animations for later.
    const quiet = document.hidden;
    applyRecord(tables, record, (t, row) => scene.put(t, row, quiet), (t, row) => scene.drop(t, row, quiet));
    feed.add(record);
    for (const m of record.marks ?? []) feed.mark(m.seq, m.undone);
    if (record.undoes) oops.settled(record.text, record.left);
    else if (byHand(record)) oops.offer(record);
    else if (record.kind === 'change' && !record.townsfolk) oops.say(NOTHING);
  },
  stats: showStats,
  lost: () => setStatus('lost', 'Lost the recorder. Trying again.'),
});

// --- Disasters and the way back ---

// The townsfolk sign what they do. Anything else is somebody's doing, whether it
// came from a button here or from psql, and may well have been a mistake.
const NOTHING = 'That did nothing. There was nothing left to ruin.';
const byHand = (r) => r.kind === 'change' && !r.townsfolk && !r.undoes && r.total > 0;

// offerLatest looks for something that happened moments ago. The stream doesn't
// carry changes of thousands of rows, and the page may have been opened just now.
async function offerLatest() {
  const res = await fetch('/api/history?limit=20');
  if (!res.ok) return;
  const latest = (await res.json()).find((r) => r.kind === 'change' && !r.townsfolk);
  if (latest && byHand(latest) && !latest.undone && Date.now() - latest.time < 20_000) oops.offer(latest);
}

for (const d of await (await fetch('/api/disasters')).json()) {
  const worst = !$('disasters').children.length;
  const b = el('button', { type: 'button', className: worst ? 'disaster worst' : 'disaster', title: `${d.sql}\n\n${d.moral}` },
    el('span', { className: 'label', textContent: d.label }), el('code', { textContent: d.sql }));
  b.addEventListener('click', async () => {
    b.disabled = true;
    try {
      const { rows } = await strike(d.id);
      if (rows === 0) oops.say(NOTHING);
    } catch (err) {
      oops.say(err.message);
    }
    b.disabled = false;
  });
  $('disasters').append(b);
}

for (const b of document.querySelectorAll('.filter button')) {
  b.addEventListener('click', () => {
    for (const o of document.querySelectorAll('.filter button')) o.ariaPressed = String(o === b);
    feed.reset(Number(b.dataset.min));
  });
}

// --- Status, numbers and notices ---

function setStatus(state, text) {
  const s = $('status');
  if (s.dataset.state !== state) s.dataset.state = state;
  if (s.textContent !== text) s.textContent = text; // screen readers read out every change
}

function showStats(s) {
  setStatus(s.state, s.state === 'recording' ? 'Recording' : s.detail || 'Starting');
  $('waiting').textContent = s.detail || 'Looking for the town';
  $('n-rate').textContent = s.perSecond >= 100 ? Math.round(s.perSecond).toLocaleString() : s.perSecond.toFixed(1);
  $('n-delay').textContent = s.delayMs ? `${s.delayMs < 100 ? s.delayMs.toFixed(1) : Math.round(s.delayMs).toLocaleString()} ms` : '-';
  $('n-records').textContent = s.records.toLocaleString();
  $('n-disk').textContent = bytes(s.logBytes + s.snapBytes);

  const list = Object.entries(s.stopped ?? {}).map(([table, why]) => [`stopped ${table} ${why}`, `No longer recording "${table}": ${why}. Changes to it are not in the history.`]);
  if (s.gap) list.push([`gap ${s.gap.seq} ${s.gap.time}`, `There is a gap in the history before ${new Date(s.gap.time).toLocaleString()}. ${s.gap.text}.`]);
  if (s.mismatch) list.push(['mismatch', `The record doesn't match the database any more: ${s.mismatch}`]);
  showNotices(list);
}

function bytes(n) {
  const units = ['bytes', 'KB', 'MB', 'GB'];
  let i = 0;
  while (n >= 1000 && i < units.length - 1) {
    n /= 1000;
    i += 1;
  }
  return `${i && n < 100 ? n.toFixed(1) : Math.round(n)} ${units[i]}`;
}

const dismissed = new Set(JSON.parse(localStorage.getItem('dismissed') ?? '[]'));
let shown = '';
function showNotices(list) {
  list = list.filter(([id]) => !dismissed.has(id));
  const now = list.map(([id]) => id).join('\n');
  if (now === shown) return;
  shown = now;
  $('notices').replaceChildren(
    ...list.map(([id, text]) => {
      const ok = el('button', { type: 'button', textContent: 'Got it' });
      const box = el('div', { className: 'notice' }, el('span', { textContent: text }), ok);
      ok.addEventListener('click', () => {
        dismissed.add(id);
        localStorage.setItem('dismissed', JSON.stringify([...dismissed]));
        box.remove();
        shown = '';
      });
      return box;
    }),
  );
}

// --- What's under the pointer ---

const tip = $('tip');
let pointer = null;
$('town').addEventListener('pointermove', (e) => (pointer = [e.offsetX, e.offsetY]));
$('town').addEventListener('pointerleave', () => {
  pointer = null;
  tip.hidden = true;
});

// People walk away from under the pointer, so look again now and then.
setInterval(() => {
  if (!pointer) return;
  const found = scene.at(...pointer);
  const lines = found && describe(found.table, found.row);
  tip.hidden = !lines;
  if (!lines) return;
  const text = lines.join('\n');
  if (tip.dataset.text !== text) {
    tip.dataset.text = text;
    tip.replaceChildren(el('b', { textContent: lines[0] }), ...lines.slice(1).map((l) => el('div', { textContent: l })));
  }
  const { clientWidth: w, clientHeight: h } = $('town');
  tip.style.left = `${Math.min(pointer[0] + 14, w - tip.offsetWidth - 4)}px`;
  tip.style.top = `${pointer[1] + 18 + tip.offsetHeight > h ? pointer[1] - tip.offsetHeight - 8 : pointer[1] + 18}px`;
}, 60);

function describe(table, row) {
  if (table === 'buildings') {
    const lines = [row.name];
    if (row.kind !== 'townhall') lines.push(`${cap(row.kind)}${row.floors > 1 ? `, ${row.floors} floors` : ''}, ${row.roof} roof`);
    for (const s of tables.shops?.values() ?? []) if (s.building_id === row.id) lines.push(`${s.name}: ${s.is_open === 't' ? `open, with ${s.special} today` : 'closed for now'}`);
    const who = [...(tables.people?.values() ?? [])].filter((p) => p.home_id === row.id).map((p) => p.name);
    if (who.length) lines.push(`Home of ${who.length > 4 ? `${who.slice(0, 3).join(', ')} and ${who.length - 3} others` : who.join(', ')}`);
    return lines;
  }
  if (table === 'people') {
    const home = tables.buildings?.get(row.home_id);
    return [row.name, `Feeling ${row.mood}`, home ? `Lives at ${home.name}` : 'Has no home'];
  }
  return [`${cap(row.kind)}${row.kind.endsWith('tree') ? '' : ' tree'}`];
}

const cap = (s) => s && s[0].toUpperCase() + s.slice(1);
