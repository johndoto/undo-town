import { applyRecord, connect, tablesOf } from './data.js';
import { el, Feed } from './feed.js';
import { NOTHING, Oops, strike } from './oops.js';
import { Rewind } from './rewind.js';
import { atHour, Scene } from './scene.js';
import { drawLogo, stepIcon } from './sprites.js';
import { agoText, clockText, Timeline } from './timeline.js';

const $ = (id) => document.getElementById(id);

drawLogo($('logo'));
const scene = new Scene($('town'), await (await fetch('/town.map')).text());
// ?hour=12 keeps the sun where it is, which is handy for pictures.
const hour = new URLSearchParams(location.search).get('hour');
scene.clock = () => (hour !== null ? atHour(Number(hour) || 0) : (rewind.past?.time ?? Date.now()));
// Undoing happens in the live town, so that is where to watch it.
const oops = new Oops($('oops'), () => rewind.live());
const feed = new Feed($('feed'), { point: (table, row) => scene.point(table, row), undo: (seq, text) => oops.undo(seq, text) });
let tables = {}; // the live town, also while looking at the past
let inView = tables; // the town in the picture
let newest = 0; // the last record we have heard of
let opened = false;

connect({
  async load(fresh, seq) {
    tables = fresh;
    newest = seq;
    if (!rewind.past) {
      inView = tables;
      scene.show(tables, !opened || document.hidden);
      await feed.reset();
    }
    opened ||= seq > 0;
    $('waiting').hidden = seq > 0;
    timeline.refresh();
    await offerLatest();
  },
  record(record) {
    newest = record.seq;
    // A hidden tab draws no frames, so don't line up animations for later.
    const quiet = document.hidden;
    const elsewhere = rewind.past !== null; // the picture shows another time
    applyRecord(tables, record, (t, row) => elsewhere || scene.put(t, row, quiet), (t, row) => elsewhere || scene.drop(t, row, quiet));
    timeline.add(record);
    feed.add(record);
    for (const m of record.marks ?? []) feed.mark(m.seq, m.undone);
    oops.hear(record);
  },
  stats: showStats,
  lost: () => setStatus('lost', 'Lost the recorder. Trying again.'),
});

// --- Rewind ---

const rewind = new Rewind({
  show(past, moment, quiet) {
    inView = past;
    scene.show(inView, quiet);
    look(moment);
    // The list follows as soon as the slider rests.
    clearTimeout(settle);
    settle = setTimeout(() => feed.rewind(moment.seq), 160);
  },
  live() {
    clearTimeout(settle);
    inView = tables;
    scene.show(inView, document.hidden, true);
    look(null);
    feed.rewind(0);
    timeline.refresh();
  },
  failed: look,
}, tablesOf);
let settle;

const timeline = new Timeline($('timeline'), {
  moment: () => rewind.past,
  to(time) {
    rewind.to(time);
    look(rewind.past);
  },
  step: (by) => rewind.step(by, newest),
  live: () => rewind.live(),
});

// look dresses the page for the past, or for now if there is no moment.
function look(moment) {
  const past = Boolean(moment);
  document.body.classList.toggle('in-past', past);
  $('then').hidden = !past;
  $('past').inert = !past;
  $('disasters').inert = past;
  $('forth').disabled = !past;
  $('live').ariaPressed = String(!past);
  $('diary-title').textContent = past ? 'Up to then' : 'What happened';
  $('town').ariaLabel = `A pixel town seen from above, drawn from the database as it ${past ? 'was at the time of the slider' : 'is right now'}`;
  if (!past) return;
  const now = timeline.now();
  $('then').textContent = clockText(moment.time, now);
  $('past-when').textContent = `${clockText(moment.time, now)}, ${agoText(now - moment.time)}.`;
  if (moment.problem) $('past-what').textContent = moment.problem;
  else if (moment.text) $('past-what').textContent = `Last thing that had happened: ${moment.text}.`;
}
look(null);
setInterval(() => rewind.past && look(rewind.past), 1000);

$('back').append(stepIcon(false));
$('forth').append(stepIcon(true));
$('back').addEventListener('click', () => rewind.step(-1, newest));
$('forth').addEventListener('click', () => rewind.step(1, newest));
$('live').addEventListener('click', () => rewind.live());
pressOne($('span'), (b) => timeline.show(Number(b.dataset.span)));

// --- Disasters and the way back ---

// offerLatest looks for something that happened moments ago. The stream doesn't
// carry changes of thousands of rows, and the page may have been opened just now.
async function offerLatest() {
  const res = await fetch('/api/history?limit=50');
  if (!res.ok) return;
  oops.catchUp(await res.json());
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

pressOne(document.querySelector('.filter'), (b) => feed.reset(Number(b.dataset.min)));

// pressOne makes a group of buttons of which one is pressed.
function pressOne(group, chosen) {
  for (const b of group.children) {
    b.addEventListener('click', () => {
      for (const o of group.children) o.ariaPressed = String(o === b);
      chosen(b);
    });
  }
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
  $('n-delay').textContent = millis(s.delayMs);
  $('n-rewind').textContent = millis(s.rewindMs);
  $('n-records').textContent = s.records.toLocaleString();
  $('n-disk').textContent = bytes(s.logBytes + s.snapBytes);

  const list = Object.entries(s.stopped ?? {}).map(([table, why]) => [`stopped ${table} ${why}`, `No longer recording "${table}": ${why}. Changes to it are not in the history.`]);
  if (s.gap) list.push([`gap ${s.gap.seq} ${s.gap.time}`, `There is a gap in the history before ${new Date(s.gap.time).toLocaleString()}. ${s.gap.text}.`]);
  if (s.mismatch) list.push(['mismatch', `The record doesn't match the database any more: ${s.mismatch}`]);
  showNotices(list);
}

function millis(ms) {
  return ms ? `${ms < 100 ? ms.toFixed(1) : Math.round(ms).toLocaleString()} ms` : '-';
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
    for (const s of inView.shops?.values() ?? []) if (s.building_id === row.id) lines.push(`${s.name}: ${s.is_open === 't' ? `open, with ${s.special} today` : 'closed for now'}`);
    const who = [...(inView.people?.values() ?? [])].filter((p) => p.home_id === row.id).map((p) => p.name);
    if (who.length) lines.push(`Home of ${who.length > 4 ? `${who.slice(0, 3).join(', ')} and ${who.length - 3} others` : who.join(', ')}`);
    return lines;
  }
  if (table === 'people') {
    const home = inView.buildings?.get(row.home_id);
    return [row.name, `Feeling ${row.mood}`, home ? `Lives at ${home.name}` : 'Has no home'];
  }
  return [`${cap(row.kind)}${row.kind.endsWith('tree') ? '' : ' tree'}`];
}

const cap = (s) => s && s[0].toUpperCase() + s.slice(1);
