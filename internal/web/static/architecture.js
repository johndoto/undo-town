// The architecture page: the parts of Undo Town as signs on a patch of grass, joined
// by roads, with the town's real changes travelling along them. What travels comes
// from the recorder's live stream (see flow.js). Nothing here is made up or looped.
import { away, DOZING, dozeOff, whenSomebodyIsThere } from './awake.js';
import { icon } from './feed.js';
import { Flow, Headline, fitDiagram, kindOf, quietNews, youNote } from './flow.js';
import { Fresh } from './fresh.js';
import { paint, TILE } from './ground.js';
import { blockIcon, canvas, drawLogo, flagIcon, stepIcon, undoIcon } from './sprites.js';
import { clockText } from './timeline.js';

const $ = (id) => document.getElementById(id);
const P = 2; // screen pixels to one pixel of art, as in the town
const CELL = TILE * P; // one tile of road, in screen pixels
const SPEED = 250; // screen pixels a second. The real trip takes milliseconds.
const COLOURS = { townsfolk: '#ffd977', hand: '#ee6a5f', back: '#8fce6f', undo: '#8fce6f', rewind: '#8fb4e6', note: '#fbf3df' };

drawLogo($('logo'));
for (const sign of document.querySelectorAll('.sign')) {
  const art = blockIcon(sign.dataset.icon);
  const scale = sign.closest('.big, .plaque') ? 3 : 2;
  art.style.width = `${art.width * scale}px`;
  art.style.height = `${art.height * scale}px`;
  sign.append(art);
}

const diagram = $('diagram');
const blocks = Object.fromEntries([...diagram.querySelectorAll('[id^="b-"]')].map((b) => [b.id.slice(2), b]));
const nowLine = (stop, text) => {
  const p = diagram.querySelector(`[data-now="${stop}"]`);
  if (p && p.textContent !== text) {
    p.textContent = text;
    p.title = text;
  }
};

// --- Where things are ---

// Every road runs along the middle of a row or a column of tiles, so that the
// grass and roads can be painted by the town's own ground painter.
let roads = {}; // kind -> [{ x, y, stop }], in screen pixels from the diagram's corner
// Everything is measured in the diagram's own pixels (offsets, not the screen), so
// the roads stay put when fit() shrinks the whole diagram for a narrow window.
function layout() {
  const box = { width: diagram.clientWidth, height: diagram.clientHeight };
  const mid = (name) => {
    const b = blocks[name];
    return [b.offsetLeft + b.offsetWidth / 2, b.offsetTop + b.offsetHeight / 2];
  };
  const snap = (v) => (Math.floor(v / CELL) + 0.5) * CELL;
  const x = (name) => snap(mid(name)[0]);
  // Three lanes: changes along the top row, rewinds in the middle, undos at the bottom.
  const [y1, y2, y3] = ['history', 'rewind', 'undo'].map((n) => snap(mid(n)[1]));
  const at = (stop, y) => ({ x: x(stop), y, stop });
  const corner = (xv, y) => ({ x: xv, y, stop: null });
  const toPage = [at('feed', y1), at('history', y1), at('stream', y1), at('page', y1)];
  roads = {
    townsfolk: [at('townsfolk', y1), at('postgres', y1), ...toPage],
    hand: [at('you', y2), at('postgres', y2), corner(x('postgres'), y1), ...toPage],
    back: [at('postgres', y3), corner(x('postgres'), y1), ...toPage],
    note: [at('postgres', y1), ...toPage],
    undo: [at('page', y3), at('undo', y3), at('postgres', y3)],
    rewind: [at('history', y1), corner(x('history'), y2), at('rewind', y2), at('page', y2)],
  };
  paintGround(box.width, box.height);
  const dots = $('dots');
  dots.width = Math.round(box.width * devicePixelRatio);
  dots.height = Math.round(box.height * devicePixelRatio);
}

function paintGround(width, height) {
  const cols = Math.ceil(width / CELL);
  const rows = Math.ceil(height / CELL);
  const tile = (v) => Math.floor(v / CELL);
  const paths = new Map();
  for (const road of Object.values(roads)) {
    for (let i = 1; i < road.length; i++) {
      const [a, b] = [road[i - 1], road[i]];
      for (let tx = Math.min(tile(a.x), tile(b.x)); tx <= Math.max(tile(a.x), tile(b.x)); tx++) {
        for (let ty = Math.min(tile(a.y), tile(b.y)); ty <= Math.max(tile(a.y), tile(b.y)); ty++) paths.set(`${tx},${ty}`, 'path');
      }
    }
  }
  // A pond in the quiet corner under the townsfolk, because it's a town.
  const pond = blocks.you;
  const top = tile(pond.offsetTop + pond.offsetHeight) + 1;
  const left = tile(pond.offsetLeft);
  const map = Array.from({ length: rows }, (_, ty) =>
    Array.from({ length: cols }, (_, tx) => (ty >= top && ty < rows - 1 && tx >= left && tx < cols - 1 && !paths.has(`${tx},${ty}`) ? '~' : '.')).join(''));
  const { ground } = paint(map, paths);
  // Cut to the frame: whole tiles would stick out and cover its right and bottom edges.
  const out = $('ground');
  out.width = Math.min(ground.width, Math.floor(width / P));
  out.height = Math.min(ground.height, Math.floor(height / P));
  out.style.width = `${out.width * P}px`;
  out.style.height = `${out.height * P}px`;
  out.getContext('2d').drawImage(ground, 0, 0);
}

// --- The dots ---

const sprites = new Map();
// sprite draws a dot: a coloured tile with a picture of what is travelling.
function sprite(dot) {
  const art = dot.kind === 'undo' ? undoIcon() : dot.kind === 'rewind' ? stepIcon(false) : dot.record ? icon(dot.record) : flagIcon();
  const key = `${dot.kind}|${dot.kind === 'undo' || dot.kind === 'rewind' ? '' : dot.record?.seq}`;
  if (sprites.has(key)) return sprites.get(key);
  const [c, g] = canvas(17, 17);
  g.fillStyle = '#3a2b38';
  g.fillRect(1, 0, 15, 17);
  g.fillRect(0, 1, 17, 15);
  g.fillStyle = COLOURS[dot.kind];
  g.fillRect(1, 1, 15, 15);
  g.fillStyle = 'rgb(255 255 255 / .35)';
  g.fillRect(2, 1, 12, 1);
  g.drawImage(art, Math.floor((17 - art.width) / 2), Math.ceil((17 - art.height) / 2));
  if (sprites.size > 300) sprites.clear();
  sprites.set(key, c);
  return c;
}

const moving = []; // { dot, road, length, began, passed }
// Until something happens, a block shows the numbers that come every second.
const started = {};
const flow = new Flow({
  said(stop, text) {
    started[stop] = true;
    nowLine(stop, text);
  },
});

function setOff(dot, now) {
  const road = roads[dot.kind];
  let length = 0;
  const marks = road.map((p, i) => (length += i ? Math.abs(p.x - road[i - 1].x) + Math.abs(p.y - road[i - 1].y) : 0));
  moving.push({ dot, road, marks, length, began: now, passed: -1 });
  if (headline.offer(dot, now)) news(dot);
}

function where({ road, marks }, d) {
  const i = Math.max(1, marks.findIndex((m) => m >= d));
  const [a, b] = [road[i - 1], road[i]];
  const t = Math.min(1, (d - marks[i - 1]) / (marks[i] - marks[i - 1] || 1));
  return [a.x + (b.x - a.x) * t, a.y + (b.y - a.y) * t];
}

const lit = new Map();
function light(stop, kind) {
  const b = blocks[stop];
  if (!b) return;
  b.dataset.kind = kind;
  b.classList.add('lit');
  clearTimeout(lit.get(stop));
  lit.set(stop, setTimeout(() => b.classList.remove('lit'), 450));
}

function reached(stop, m) {
  const { dot } = m;
  light(stop, dot.kind);
  // For tools/flowcheck.mjs, which checks that every change makes the whole trip.
  diagram.dispatchEvent(new CustomEvent('reached', { detail: { stop, kind: dot.kind, seq: dot.record?.seq ?? dot.seq ?? 0 } }));
  if (stop === 'page' && dot.text) nowLine('page', `${dot.kind === 'rewind' ? 'Showed the past' : 'Just now'}: ${dot.text}`);
  if (stop === 'you' && dot.text) nowLine('you', `Last: ${dot.text}`);
}

function frame(now) {
  for (const dot of flow.due(now)) setOff(dot, now);
  const g = $('dots').getContext('2d');
  const s = devicePixelRatio;
  g.setTransform(1, 0, 0, 1, 0, 0);
  g.clearRect(0, 0, g.canvas.width, g.canvas.height);
  g.imageSmoothingEnabled = false;
  for (const m of [...moving]) {
    const d = ((now - m.began) / 1000) * SPEED;
    // Light up each part as the dot gets there.
    while (m.passed + 1 < m.road.length && m.marks[m.passed + 1] <= d) {
      m.passed += 1;
      if (m.road[m.passed].stop) reached(m.road[m.passed].stop, m);
    }
    if (d >= m.length) {
      moving.splice(moving.indexOf(m), 1);
      flow.arrived(m.dot, now);
      headline.arrived(m.dot, now);
      continue;
    }
    // A short trail, then the dot itself, on the grid of the art.
    g.fillStyle = COLOURS[m.dot.kind];
    for (const [back, size] of [[34, 6], [24, 8]]) {
      if (d < back) continue;
      const [tx, ty] = where(m, d - back);
      g.globalAlpha = 0.55;
      g.fillRect(Math.round((tx - size / 2) / P) * P * s, Math.round((ty - size / 2) / P) * P * s, size * s, size * s);
    }
    g.globalAlpha = 1;
    const [x, y] = where(m, d);
    const art = sprite(m.dot);
    const left = Math.round((x - (art.width * P) / 2) / P) * P;
    const top = Math.round((y - (art.height * P) / 2) / P) * P;
    g.drawImage(art, left * s, top * s, art.width * P * s, art.height * P * s);
    const n = m.dot.record?.total ?? 0;
    if (n > 1) badge(g, `×${n.toLocaleString()}`, (left + art.width * P - 4) * s, (top - 6) * s, s);
  }
  requestAnimationFrame(frame);
}

function badge(g, text, x, y, s) {
  g.font = `bold ${11 * s}px ui-rounded, "Segoe UI", system-ui, sans-serif`;
  const w = g.measureText(text).width + 8 * s;
  g.fillStyle = '#3a2b38';
  g.fillRect(x, y, w, 15 * s);
  g.fillStyle = '#fbf3df';
  g.fillText(text, x + 4 * s, y + 11.5 * s);
}

// --- Words under the diagram ---

const WHAT = {
  townsfolk: (t) => [`The townsfolk: ${t}.`, 'Signed by them, so it is ordinary life. From Postgres through the change feed into the history files, and out to every open page.'],
  hand: (t) => [`Somebody's doing: ${t}.`, `Not signed by the townsfolk, so the town page offers to undo it${open ? '' : ', whether it came from a button or from psql'}.`],
  back: (t) => [`An undo came back: ${t}.`, 'An undo is an ordinary transaction, so it goes on record like any other change, and can itself be undone.'],
  undo: (_, dot) => [dot.how === 'restore' ? 'Putting something back as it was.' : `Undo pressed for record ${dot.seq}.`, 'It goes to Postgres as ordinary SQL, in one transaction. Then it comes back through the change feed like any change.'],
  rewind: (t) => [`The slider looked back${t ? ` to: ${t}` : ''}.`, 'A past moment is rebuilt from a snapshot and the history files. The live database is never asked.'],
  note: (t) => [`${t}.`, 'The recorder notes this down in the history files too.'],
};
const headline = new Headline(); // whose news it is: the visitor's own change comes first
let told = null; // the newest dot put into words

// In public mode (see /api/about) visitors can't reach psql, so the page doesn't
// offer it.
let open = false;
fetch('/api/about').then((r) => r.json()).then(({ public: on }) => {
  open = Boolean(on);
  const note = $('b-you').querySelector('.note');
  if (note.textContent !== youNote(open)) note.textContent = youNote(open);
}).catch(() => {});
function news(dot) {
  told = { dot, at: Date.now() };
  showNews('moving', ...WHAT[dot.kind](dot.text ?? '', dot));
}

function showNews(state, first, then) {
  const box = $('news');
  box.dataset.state = state;
  if ($('news-first').textContent !== first) $('news-first').textContent = first;
  if ($('news-then').textContent !== then) $('news-then').textContent = then;
}

let heard = -Infinity; // when the stream last brought something, by the wall clock
// link is how the live stream is: 'open' once it has brought stats, 'dozing' from
// the recorder's bye until a new stream is open, and 'lost' otherwise.
let link = 'lost';
let paused = null;
setInterval(() => {
  const state = flow.state(performance.now(), link);
  if (state !== 'moving') showNews(state, ...quietNews(state, { quietFor: Date.now() - heard, paused: paused?.paused, open }));
  else if (told && flow.skipped) $('news-then').textContent = `${flow.skipped.toLocaleString()} more came too fast to draw since this page opened.`;
}, 250);

// --- The stream ---

// The public demo starts its town afresh now and then. This page shows no time
// for it, but follows the town into its next life by loading again.
const fresh = new Fresh(null);
fresh.start();

function listen() {
  const stream = new EventSource('/api/events?after=now&diagram=1');
  stream.addEventListener('record', (e) => {
    const record = JSON.parse(e.data);
    heard = Date.now();
    flow.record(record, performance.now());
    if (kindOf(record) === 'hand') nowLine('you', `Last: ${record.text}`);
  });
  stream.addEventListener('signal', (e) => {
    heard = Date.now();
    flow.signal(JSON.parse(e.data), performance.now());
  });
  // A change too big for the stream, or a fresh start. Ask the history what it was.
  stream.addEventListener('reload', async (e) => {
    const seq = Number(e.data);
    try {
      const [record] = await (await fetch(`/api/history?before=${seq + 1}&limit=1`)).json();
      if (record?.seq === seq) {
        heard = Date.now();
        flow.record(record, performance.now());
      }
    } catch {
      // the stream says soon enough if the recorder is gone
    }
  });
  stream.addEventListener('stats', (e) => {
    fresh.found();
    link = 'open';
    stats(JSON.parse(e.data));
  });
  stream.addEventListener('bye', (e) => {
    stream.close();
    link = 'dozing';
    setStatus('dozing', DOZING);
    dozeOff(listen, Number(e.data) || 0);
  });
  stream.addEventListener('error', () => {
    link = 'lost';
    fresh.lost();
    setStatus('lost', fresh.resetting ? 'Making a fresh town' : 'Lost the recorder. Trying again.');
    // Nobody is there: try again once somebody is (see data.js).
    if (away()) {
      stream.close();
      whenSomebodyIsThere(listen, 0);
      return;
    }
    if (stream.readyState === EventSource.CLOSED) setTimeout(listen, 2000);
  });
}

function stats(s) {
  setStatus(s.state, s.state === 'recording' ? 'Recording' : s.detail || 'Starting');
  nowLine('postgres', `${s.perSecond >= 100 ? Math.round(s.perSecond).toLocaleString() : s.perSecond.toFixed(1)} changes a second`);
  nowLine('feed', `Commit to disk: ${millis(s.delayMs)}`);
  nowLine('history', `${s.records.toLocaleString()} records, ${bytes(s.logBytes + s.snapBytes)}`);
  nowLine('stream', `${s.watching} ${s.watching === 1 ? 'page' : 'pages'} listening`);
  if (!started.rewind) nowLine('rewind', s.rewindMs ? `Last rewind took ${millis(s.rewindMs)}` : 'No rewinds yet');
  if (s.townsfolk) {
    paused = s.townsfolk;
    blocks.townsfolk.classList.toggle('paused', paused.paused);
    nowLine('townsfolk', paused.paused ? `Paused since ${clockText(paused.since)}` : 'Going about their day');
  }
}

function setStatus(state, text) {
  const s = $('status');
  if (s.dataset.state !== state) s.dataset.state = state;
  if (s.textContent !== text) s.textContent = text;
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

nowLine('undo', 'Nothing undone yet');
nowLine('you', 'Nothing by hand yet');
nowLine('page', 'Waiting for the first change');
// A window too narrow for the diagram shrinks it (down to half) rather than hiding
// Postgres and the townsfolk off to the side, and a window too short shrinks it a
// little (see HEIGHT_FLOOR) so the legend and the news under it can still be seen.
const scroller = diagram.parentElement;
const main = scroller.parentElement;
const foot = document.querySelector('.how-foot');
// The news grows when its words wrap. Room is kept for the tallest it has been at
// this width, so the diagram doesn't shrink and grow back with every line of news.
let footRoom = { width: 0, height: 0 };
function fit() {
  const pad = getComputedStyle(scroller);
  const box = getComputedStyle(main);
  const width = document.documentElement.clientWidth;
  if (footRoom.width !== width) footRoom = { width, height: 0 };
  footRoom.height = Math.max(footRoom.height, foot.offsetHeight);
  const top = scroller.getBoundingClientRect().top + scrollY + parseFloat(pad.paddingTop);
  const under = parseFloat(pad.paddingBottom) + parseFloat(box.rowGap) + footRoom.height + parseFloat(box.paddingBottom);
  const { scale, dx, scrolls } = fitDiagram({
    roomW: scroller.clientWidth - parseFloat(pad.paddingLeft) - parseFloat(pad.paddingRight),
    roomH: document.documentElement.clientHeight - top - under,
    width: diagram.offsetWidth,
    height: diagram.offsetHeight,
  });
  diagram.style.transform = scale < 1 ? `translateX(${dx}px) scale(${scale})` : '';
  diagram.style.marginBottom = scale < 1 ? `${-Math.floor(diagram.offsetHeight * (1 - scale))}px` : '';
  // Shrunk to fit, there is nothing to the side to scroll to (the full-size box
  // would still make room for it).
  scroller.style.overflowX = scrolls ? '' : 'hidden';
}
layout();
fit();
new ResizeObserver(() => {
  layout();
  fit();
}).observe(diagram);
new ResizeObserver(() => fit()).observe(scroller);
new ResizeObserver(() => fit()).observe(foot);
addEventListener('resize', fit); // a window only made shorter resizes none of them
listen();
requestAnimationFrame(frame);
