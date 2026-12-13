// All the art in the town, drawn here in code, pixel by pixel. There are no image
// files. Every function returns a small canvas that the scene copies from.

const INK = '#3a2b38'; // the outline around everything

// Each colour is a ramp: shade, base, light.
const ROOFS = {
  red: ['#93393d', '#c4544b', '#e58064'],
  orange: ['#a9552b', '#dd853c', '#f5b25f'],
  plum: ['#5f3a5f', '#8c5784', '#b982a9'],
  teal: ['#2a6166', '#3f918c', '#74c4b1'],
  blue: ['#35507f', '#4f78b1', '#86add7'],
  green: ['#3d6a3d', '#5f9650', '#93c16b'],
  brown: ['#5f4435', '#8d6748', '#b78f66'],
  pink: ['#ab5878', '#df87a2', '#f7b6c4'],
};
const WALLS = {
  cream: ['#d8c096', '#f2e1bb', '#fdf3d9'],
  white: ['#c5cad0', '#eceeed', '#ffffff'],
  peach: ['#d99c7c', '#f4c4a1', '#fddec4'],
  mint: ['#97c2a3', '#c3e3c3', '#e0f4db'],
  sky: ['#8fb3cd', '#bbd9e8', '#dceef6'],
  butter: ['#d9b75e', '#f4db8c', '#fdeeba'],
  brick: ['#9a5847', '#c07a62', '#d89d83'],
  lilac: ['#a190bf', '#cdbfe1', '#e6ddf2'],
};
const SHIRTS = {
  red: '#d2514d', blue: '#4d7fc4', green: '#5c9c56', yellow: '#efc146',
  purple: '#8a62b5', orange: '#e58a3e', white: '#f1efe6', teal: '#3f9c95',
};
const HAIRS = { black: '#33293a', brown: '#6e4a35', ginger: '#c8662f', blonde: '#e8c368', grey: '#9b9aa3', white: '#e9e6e0' };
const SKINS = ['#f6cfae', '#e3ab82', '#c08560', '#8d5b42', '#f1bf9a'];
const TRADES = {
  bakery: '#d9823b', books: '#8c5784', flowers: '#df6f93', cheese: '#e2b23c',
  tea: '#5f9650', toys: '#4f78b1', hats: '#3f918c', soup: '#c4544b',
};

export function canvas(w, h) {
  const c = document.createElement('canvas');
  c.width = w;
  c.height = h;
  return [c, c.getContext('2d', { willReadFrequently: true })];
}

export function hash(n, salt = 0) {
  let h = (Math.imul(Number(n) | 0, 374761393) + Math.imul(salt, 668265263)) | 0;
  h = Math.imul(h ^ (h >>> 13), 1274126177);
  return ((h ^ (h >>> 16)) >>> 0) / 4294967296;
}

const textHash = (s) => [...s].reduce((h, c) => (Math.imul(h, 31) + c.codePointAt(0)) | 0, 7);

// Somebody in psql can write any colour. If the browser knows its name, it works,
// so gold roofs are possible. Anything else still gets a colour of its own.
const mixed = new Map();
function ramp(table, name) {
  if (Object.hasOwn(table, name)) return table[name];
  if (!mixed.has(name)) {
    const known = name && CSS.supports('color', name);
    const [, g] = canvas(1, 1);
    g.fillStyle = known ? name : `hsl(${Math.abs(textHash(name || '')) % 360} 45% 55%)`;
    g.fillRect(0, 0, 1, 1);
    const [r, gr, b] = g.getImageData(0, 0, 1, 1).data;
    const shade = (f, to) => `rgb(${[r, gr, b].map((v) => Math.round(v + (to - v) * f)).join(' ')})`;
    mixed.set(name, [shade(0.32, 30), shade(0, 0), shade(0.32, 255)]);
  }
  return mixed.get(name);
}

// colourOf gives the main colour behind a name in the database, or undefined for a
// column that isn't a colour.
export function colourOf(column, name) {
  if (!name) return undefined;
  if (column === 'roof') return ramp(ROOFS, name)[1];
  if (column === 'walls') return ramp(WALLS, name)[1];
  if (column === 'shirt') return ramp({}, SHIRTS[name] ?? name)[1];
  if (column === 'hair') return ramp({}, HAIRS[name] ?? name)[1];
  return undefined;
}

const px = (g, color, x, y, w = 1, h = 1) => {
  g.fillStyle = color;
  g.fillRect(Math.round(x), Math.round(y), w, h);
};

// outline puts a dark edge around whatever has been drawn so far.
function outline(c, g, color = INK) {
  const { width: w, height: h } = c;
  const src = g.getImageData(0, 0, w, h).data;
  const solid = (x, y) => x >= 0 && y >= 0 && x < w && y < h && src[(y * w + x) * 4 + 3] > 200;
  g.fillStyle = color;
  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      if (!solid(x, y) && (solid(x - 1, y) || solid(x + 1, y) || solid(x, y - 1) || solid(x, y + 1))) g.fillRect(x, y, 1, 1);
    }
  }
}

// --- Little pictures written as text ---

function bitmap(rows, colors) {
  const [c, g] = canvas(rows[0].length, rows.length);
  rows.forEach((row, y) => [...row].forEach((ch, x) => colors[ch] && px(g, colors[ch], x, y)));
  return c;
}

const SIGNS = {
  bakery: [['.bbb.', 'bybyb', 'bbbbb', '.....'], { b: '#b8733a', y: '#f2c77e' }],
  books: [['rrgbb', 'rrgbb', 'rrgbb', 'rrgbb'], { r: '#c4544b', g: '#5f9650', b: '#4f78b1' }],
  flowers: [['.p.p.', 'pypyp', '.pgp.', '..g..'], { p: '#df6f93', y: '#f7d560', g: '#4c8548' }],
  cheese: [['...yy', '.yyoy', 'yoyyy', 'yyyoy'], { y: '#f4cc52', o: '#c99327' }],
  tea: [['.s.s.', 'wwww.', 'wwwww', '.ww..'], { w: '#4f78b1', s: '#aab6c2' }],
  toys: [['.yy..', 'oyy..', '.yyyy', '.yyy.'], { y: '#eebc3f', o: '#df6f3b' }],
  hats: [['.ppp.', '.ppp.', '.rrr.', 'ppppp'], { p: '#5a4668', r: '#df6f93' }],
  soup: [['.s.s.', 'ooooo', 'bbbbb', '.bbb.'], { s: '#aab6c2', o: '#e58a3e', b: '#8a6547' }],
};
const MOODS = {
  happy: [['.....', '.k.k.', '.....', 'k...k', '.kkk.'], { k: '#4a8a45' }],
  sleepy: [['bbbb.', '..b..', '.b...', 'bbbb.', '.....'], { b: '#4f78b1' }],
  hungry: [['..g..', '.rr..', 'rrrr.', 'rrrr.', '.rr..'], { r: '#cf4d47', g: '#4c8548' }],
  singing: [['..bbb', '..b.b', '..b.b', 'bbb..', 'bb...'], { b: '#8a62b5' }],
  'in love': [['.r.r.', 'rrrrr', 'rrrrr', '.rrr.', '..r..'], { r: '#e0567a' }],
  grumpy: [['k...k', '.k.k.', '.....', '.kkk.', 'k...k'], { k: '#b3473f' }],
  curious: [['.oo..', 'o..o.', '..o..', '.....', '..o..'], { o: '#cf8427' }],
  proud: [['..y..', 'yyyyy', '.yyy.', '.yyy.', 'yy.yy'], { y: '#e0a82e' }],
  lost: [['..k..', '..k..', '..k..', '.....', '..k..'], { k: '#b3473f' }],
};

const bubbles = new Map();
export function bubble(mood) {
  if (!bubbles.has(mood)) {
    const [c, g] = canvas(13, 14);
    px(g, '#fffdf4', 2, 1, 9, 10);
    px(g, '#fffdf4', 1, 2, 11, 8);
    px(g, '#fffdf4', 5, 11, 2, 1);
    outline(c, g);
    const art = Object.hasOwn(MOODS, mood) ? MOODS[mood] : MOODS.curious;
    g.drawImage(bitmap(...art), 4, 3);
    bubbles.set(mood, c);
  }
  return bubbles.get(mood);
}

// --- Buildings ---

// The ground line inside a building sprite, and the empty margin on its left.
export const BASE = 92;
export const PAD = 8;

function roofSlope(g, r, x, top, w, h, inset, round = false) {
  for (let i = 0; i < h; i++) {
    let cut = Math.round((1 - i / (h - 1)) * inset);
    if (round && i < 2) cut += 2 - i;
    const y = top + i;
    const course = Math.floor(i / 4);
    px(g, i % 4 === 3 ? r[0] : r[1], x + cut, y, w - cut * 2, 1);
    for (let k = cut; k < w - cut; k++) {
      if (i % 4 === 2 && (k + course * 3) % 6 === 0) px(g, r[0], x + k, y);
      if (i % 4 === 0 && (k + course * 3) % 6 === 2) px(g, r[2], x + k, y, 2, 1);
    }
    px(g, r[0], x + w - cut - 2, y, 2, 1);
  }
  const cut = inset + (round ? 2 : 0);
  px(g, r[2], x + cut, top, w - cut * 2, 1);
}

function windowAt(g, lights, x, y, w = 5, h = 5) {
  px(g, '#fbf5e6', x - 1, y - 1, w + 2, h + 2);
  px(g, '#5d7f9c', x, y, w, h);
  px(g, '#a5cbdc', x, y, 2, 2);
  if (w >= 5) px(g, '#fbf5e6', x + Math.floor(w / 2), y, 1, h);
  lights.push([x, y, w, h]);
}

function flowerBox(g, id, x, y, w) {
  px(g, '#8a5c3e', x - 1, y, w + 2, 2);
  const bloom = ['#e2607f', '#f4cf57', '#f6f0ea', '#c85fa8'][Math.floor(hash(id, 5) * 4)];
  for (let i = 0; i < w + 2; i++) px(g, i % 2 ? '#5f9650' : bloom, x - 1 + i, y - 1);
}

function door(g, id, x, y, w = 6, h = 9) {
  const color = ['#7d4b35', '#3f6f7a', '#8f3f46', '#4e6d43'][Math.floor(hash(id, 2) * 4)];
  px(g, '#fbf5e6', x - 1, y - h - 1, w + 2, h + 1);
  px(g, color, x, y - h, w, h);
  px(g, 'rgba(255,255,255,.22)', x, y - h, 1, h);
  px(g, '#f4cf57', x + w - 2, y - Math.ceil(h / 2));
  px(g, '#b9aca0', x - 1, y, w + 2, 1);
}

function wallBlock(g, w, x, top, width) {
  px(g, w[1], x, top, width, BASE - top);
  px(g, w[2], x, top, 2, BASE - top);
  px(g, w[0], x + width - 3, top, 3, BASE - top);
  px(g, '#a3968d', x, BASE - 2, width, 2);
  for (let i = 1; i < width; i += 5) px(g, '#857970', x + i, BASE - 2, 1, 2);
}

function shopFront(g, lights, shop, x, width, doorX) {
  const color = ramp(TRADE_RAMPS, shop.trade)[1];
  const open = shop.is_open !== 'f';
  const left = doorX > x + width / 2 ? x + 3 : doorX + 9;
  const w = (doorX > x + width / 2 ? doorX - 3 : x + width - 3) - left;
  if (open) {
    windowAt(g, lights, left, BASE - 9, w, 6);
    px(g, '#8a5c3e', left - 1, BASE - 3, w + 2, 1);
  } else {
    px(g, '#8b7b70', left - 1, BASE - 10, w + 2, 8);
    for (let i = 0; i < 8; i += 2) px(g, '#75665d', left - 1, BASE - 10 + i, w + 2, 1);
  }
  const depth = open ? 5 : 2;
  for (let i = -1; i < width + 1; i++) {
    const stripe = Math.floor((i + 1) / 3) % 2;
    px(g, stripe ? '#fff8ea' : color, x + i, BASE - 15, 1, depth);
    if (open && (i + 1) % 3 === 1) px(g, stripe ? '#fff8ea' : color, x + i, BASE - 10, 1, 1);
  }
  px(g, 'rgba(58,43,56,.25)', x - 1, BASE - 15 + depth - 1, width + 2, 1);
}
const TRADE_RAMPS = Object.fromEntries(Object.entries(TRADES).map(([k, v]) => [k, [v, v, v]]));

function hangingSign(g, shop, x, y) {
  px(g, INK, x - 2, y, 9, 1);
  px(g, '#fff3d6', x - 1, y + 2, 9, 8);
  px(g, INK, x - 1, y + 1, 9, 1);
  px(g, INK, x - 1, y + 10, 9, 1);
  px(g, INK, x - 2, y + 2, 1, 8);
  px(g, INK, x + 8, y + 2, 1, 8);
  const art = Object.hasOwn(SIGNS, shop.trade) ? SIGNS[shop.trade] : SIGNS.toys;
  g.drawImage(bitmap(...art), x + 1, y + 4);
}

function smallHouse(g, b, shop, lights) {
  const id = b.id;
  const cottage = b.kind === 'cottage';
  const tall = b.kind === 'townhouse';
  const floors = Math.min(Math.max(Number(b.floors) || 1, 1), 4);
  const w = ramp(WALLS, b.walls);
  const r = ramp(ROOFS, b.roof);
  const width = tall ? 24 : cottage ? 26 : 28;
  const x = PAD + (32 - width) / 2;
  const groundH = shop ? 16 : 13;
  const top = BASE - groundH - (floors - 1) * 10;
  wallBlock(g, w, x, top, width);

  // Some houses have timber frames.
  if (!cottage && hash(id, 1) < 0.45) {
    const beam = '#8a6248';
    for (let f = 1; f < floors; f++) px(g, beam, x, BASE - groundH - (f - 1) * 10, width, 1);
    for (const at of [0, Math.floor(width / 2), width - 1]) if (floors > 1) px(g, beam, x + at, top, 1, (floors - 1) * 10);
  }

  const doorLeft = hash(id, 3) < 0.5;
  const doorX = doorLeft ? x + 4 : x + width - 10;
  door(g, id, doorX, BASE - 1);
  if (shop) shopFront(g, lights, shop, x, width, doorX);
  else {
    const wx = doorLeft ? x + width - 9 : x + 4;
    windowAt(g, lights, wx, BASE - 10);
    if (width > 24) flowerBox(g, id, wx, BASE - 4, 5);
  }
  for (let f = 1; f < floors; f++) {
    const y = BASE - groundH - f * 10 + 3;
    windowAt(g, lights, x + 4, y);
    windowAt(g, lights, x + width - 9, y);
    if (hash(id, 10 + f) < 0.5) {
      flowerBox(g, id, x + 4, y + 6, 5);
      flowerBox(g, id, x + width - 9, y + 6, 5);
    }
  }

  // Roof, chimney and dormer.
  const roofH = tall ? 18 : cottage ? 17 : 15;
  const roofTop = top - roofH + 3;
  const chimneyX = doorLeft ? x + width - 9 : x + 5;
  px(g, '#a9624f', chimneyX, roofTop - 5, 5, 10);
  px(g, '#c4816a', chimneyX, roofTop - 5, 2, 10);
  px(g, '#7e4a3f', chimneyX - 1, roofTop - 6, 7, 2);
  roofSlope(g, r, x - 3, roofTop, width + 6, roofH, tall ? 8 : cottage ? 4 : 6, cottage);
  px(g, 'rgba(58,43,56,.28)', x, top + 3, width, 1);
  if (tall || (!cottage && hash(id, 4) < 0.6)) {
    const mid = x + width / 2;
    const y = roofTop + (tall ? 7 : 5);
    for (let i = 0; i < 5; i++) px(g, i === 4 ? r[0] : r[2], mid - 2 - i, y + i - 1, 4 + i * 2, 1);
    px(g, w[1], mid - 4, y + 4, 8, 5);
    windowAt(g, lights, mid - 2, y + 4, 4, 4);
  }
  return { chimney: [chimneyX + 2, roofTop - 7], top: roofTop - 6, sign: shop && [x + width + 1, BASE - 25] };
}

function windmill(g, b, lights) {
  const w = ramp(WALLS, b.walls);
  const r = ramp(ROOFS, b.roof);
  const cx = PAD + 16;
  const h = 36;
  for (let i = 0; i < h; i++) {
    const half = Math.round(7 + (i / h) * 5);
    px(g, w[1], cx - half, BASE - h + i, half * 2, 1);
    px(g, w[2], cx - half, BASE - h + i, 3, 1);
    px(g, w[0], cx + half - 4, BASE - h + i, 4, 1);
  }
  px(g, '#a3968d', cx - 12, BASE - 3, 24, 3);
  for (let i = 0; i < 24; i += 5) px(g, '#857970', cx - 12 + i, BASE - 3, 1, 3);
  door(g, b.id, cx - 3, BASE - 1);
  windowAt(g, lights, cx - 2, BASE - 21, 4, 5);
  [4, 7, 9, 10, 10, 11, 11, 11, 10].forEach((half, i) => {
    px(g, i % 3 === 2 ? r[0] : r[1], cx - half, BASE - h - 7 + i, half * 2, 1);
    px(g, r[2], cx - half + 1, BASE - h - 7 + i, 3, 1);
  });
  return { blades: [cx, BASE - h - 1], top: BASE - h - 8 };
}

function townHall(g, b, lights) {
  const w = ramp(WALLS, b.walls);
  const r = ramp(ROOFS, b.roof);
  const x = PAD + 3;
  const width = 58;
  const top = BASE - 27;
  wallBlock(g, w, x, top, width);
  for (const at of [5, 14, 39, 48]) {
    windowAt(g, lights, x + at, BASE - 11, 5, 6);
    windowAt(g, lights, x + at, BASE - 22, 5, 5);
    flowerBox(g, at, x + at, BASE - 16, 5);
  }
  roofSlope(g, r, x - 3, top - 13, width + 6, 16, 9);
  // The tower in the middle.
  const cx = x + width / 2;
  const tt = BASE - 54;
  px(g, w[1], cx - 9, tt, 18, 54);
  px(g, w[2], cx - 9, tt, 2, 54);
  px(g, w[0], cx + 6, tt, 3, 54);
  px(g, w[0], cx - 9, BASE - 28, 18, 1);
  px(g, w[0], cx - 9, tt + 16, 18, 1);
  px(g, INK, cx - 5, tt + 3, 10, 10);
  px(g, '#fffdf4', cx - 4, tt + 4, 8, 8);
  px(g, '#fffdf4', cx - 5, tt + 5, 10, 6);
  windowAt(g, lights, cx - 2, BASE - 24, 4, 6);
  // Double doors with steps.
  px(g, '#fbf5e6', cx - 6, BASE - 14, 12, 12);
  px(g, '#7d4b35', cx - 5, BASE - 12, 10, 11);
  px(g, '#7d4b35', cx - 4, BASE - 13, 8, 1);
  px(g, INK, cx, BASE - 13, 1, 12);
  px(g, '#f4cf57', cx - 2, BASE - 7);
  px(g, '#f4cf57', cx + 2, BASE - 7);
  px(g, '#cfc3b6', cx - 8, BASE - 2, 16, 1);
  px(g, '#b5a89b', cx - 9, BASE - 1, 18, 1);
  for (let i = 0; i < 13; i++) {
    const half = Math.round(1 + (i / 12) * 10);
    px(g, i % 4 === 3 ? r[0] : r[1], cx - half, tt - 12 + i, half * 2, 1);
    px(g, r[2], cx - half, tt - 12 + i, 2, 1);
    px(g, r[0], cx + half - 2, tt - 12 + i, 2, 1);
  }
  return { flag: [cx, tt - 13], clock: [cx, tt + 8], top: tt - 24 };
}

const buildings = new Map();

// building returns { image, lights, chimney, blades, flag, clock, top }. Positions
// are inside the image. lights are the windows, for the scene to light at night.
export function building(b, shop) {
  const key = [b.id, b.kind, b.floors, b.walls, b.roof, shop?.trade, shop?.is_open].join('|');
  let s = buildings.get(key);
  if (!s) {
    const width = b.kind === 'townhall' ? 64 : 32;
    const [image, g] = canvas(width + PAD * 2, BASE + 2);
    const lights = [];
    const extra =
      b.kind === 'townhall' ? townHall(g, b, lights) : b.kind === 'windmill' ? windmill(g, b, lights) : smallHouse(g, b, shop, lights);
    outline(image, g);
    if (extra.sign) hangingSign(g, shop, ...extra.sign);
    s = { image, lights, width, ...extra };
    if (buildings.size > 3000) buildings.clear();
    buildings.set(key, s);
  }
  return s;
}

// --- Trees ---

const LEAVES = {
  oak: ['#3b6b3f', '#57924b', '#83b85c'],
  pine: ['#2c5a4a', '#3f7d5b', '#62a06c'],
  birch: ['#6f9440', '#9bbd55', '#c6da7c'],
  cherry: ['#c46a8d', '#ec9fb8', '#fbcdd8'],
  apple: ['#437a3e', '#669f4b', '#97c465'],
};

function leafBall(g, r, cx, cy, rad, seed) {
  for (let y = -rad; y <= rad; y++) {
    for (let x = -rad; x <= rad; x++) {
      const d = x * x + y * y;
      if (d > rad * rad + rad * 0.6) continue;
      const lit = (-x - y * 1.5) / rad + (hash(x * 31 + y, seed) - 0.5) * 0.9;
      px(g, lit > 0.75 ? r[2] : lit < -0.75 ? r[0] : r[1], cx + x, cy + y);
    }
  }
}

const trees = new Map();

// tree returns a canvas whose bottom middle is where the trunk meets the ground.
export function tree(kind, size, variant) {
  const key = `${kind}|${size}|${variant}`;
  if (!trees.has(key)) {
    const [c, g] = canvas(28, 36);
    const r = ramp(LEAVES, kind);
    const s = Math.min(Math.max(Number(size) || 1, 1), 3);
    const bark = kind === 'birch' ? '#e9e4d8' : '#7a543c';
    const trunkH = 3 + s * 2;
    px(g, bark, 13, 35 - trunkH, s === 1 ? 1 : 2, trunkH);
    if (kind === 'birch') px(g, '#6b6460', 13, 33 - s, 1, 1);
    if (kind === 'pine') {
      const tiers = s + 1;
      for (let t = 0; t < tiers; t++) {
        const base = 35 - trunkH - t * 5;
        const half = 3 + s * 2 - t * 2;
        for (let i = 0; i < 7; i++) {
          const hw = Math.max(1, Math.round(half * (1 - i / 7)));
          px(g, i === 0 ? r[0] : r[1], 14 - hw, base - i, hw * 2, 1);
          px(g, r[2], 14 - hw, base - i, Math.max(1, hw >> 1), 1);
        }
      }
    } else {
      const rad = [0, 4, 6, 8][s];
      const cy = 35 - trunkH - rad + 1;
      if (s > 1) {
        leafBall(g, r, 14 - Math.round(rad * 0.6), cy + 2, rad - 2, variant);
        leafBall(g, r, 14 + Math.round(rad * 0.6), cy + 2, rad - 2, variant + 1);
      }
      leafBall(g, r, 14, cy, kind === 'birch' ? rad - 1 : rad, variant + 2);
      if (kind === 'apple' && s > 1) {
        for (let i = 0; i < s * 2; i++) px(g, '#d8453f', 14 + (hash(i, variant) - 0.5) * rad * 1.8, cy + (hash(i, variant + 9) - 0.3) * rad, 2, 2);
      }
    }
    outline(c, g, kind === 'cherry' ? '#7a3f5c' : '#29453a');
    trees.set(key, c);
  }
  return trees.get(key);
}

// --- People ---

const folk = new Map();

// person returns a canvas of 10 by 14. step is 0 (standing), 1 or 2 (walking).
export function person(p, step, left) {
  const key = [p.id, p.shirt, p.hair, step, left].join('|');
  if (!folk.has(key)) {
    const [c, g] = canvas(10, 14);
    const skin = SKINS[Math.floor(hash(p.id, 21) * SKINS.length)];
    const hair = ramp({}, HAIRS[p.hair] ?? p.hair)[1];
    const shirt = ramp({}, SHIRTS[p.shirt] ?? p.shirt)[1];
    const up = step === 0 ? 0 : 1;
    px(g, skin, 3, 2 + up, 4, 4);
    px(g, hair, 3, 1 + up, 4, 2);
    px(g, hair, left ? 6 : 3, 2 + up, 1, hash(p.id, 22) < 0.5 ? 4 : 2);
    px(g, INK, left ? 3 : 6, 4 + up);
    px(g, shirt, 2, 6 + up, 6, 4);
    px(g, skin, step === 2 ? 2 : 7, 8 + up, 1, 1);
    const legs = hash(p.id, 23) < 0.5 ? '#4d4a66' : '#6b4f42';
    if (step === 0) px(g, legs, 3, 10, 4, 2);
    if (step === 1) px(g, legs, 2, 11, 2, 1), px(g, legs, 6, 11, 2, 1);
    if (step === 2) px(g, legs, 4, 11, 2, 1);
    outline(c, g);
    if (folk.size > 4000) folk.clear();
    folk.set(key, c);
  }
  return folk.get(key);
}

// --- Scenery that isn't in the database ---

export function lamp() {
  const [c, g] = canvas(9, 24);
  px(g, '#4b4658', 4, 8, 1, 14);
  px(g, '#4b4658', 3, 21, 3, 2);
  px(g, '#ffe9a8', 3, 4, 3, 4);
  px(g, '#4b4658', 2, 3, 5, 1);
  px(g, '#4b4658', 3, 2, 3, 1);
  outline(c, g);
  return c;
}

export function fountain(frame) {
  const [c, g] = canvas(34, 30);
  const stone = ['#8f8a94', '#b9b5ba', '#dad7d6'];
  const ring = (cx, cy, rx, ry, color) => {
    for (let y = -ry; y <= ry; y++) {
      const half = Math.round(rx * Math.sqrt(1 - (y / (ry + 0.4)) ** 2));
      px(g, color, cx - half, cy + y, half * 2, 1);
    }
  };
  ring(17, 22, 15, 6, stone[0]);
  ring(17, 20, 15, 6, stone[2]);
  ring(17, 20, 13, 5, '#5fb0cf');
  for (let i = 0; i < 5; i++) px(g, '#b9e4ee', 7 + ((i * 7 + frame * 2) % 20), 17 + ((i * 3) % 6), 3, 1);
  px(g, stone[1], 15, 10, 4, 10);
  px(g, stone[2], 15, 10, 1, 10);
  ring(17, 10, 6, 2, stone[1]);
  ring(17, 9, 5, 1, '#8fd0e2');
  outline(c, g);
  for (let i = 0; i < 8; i++) {
    const t = (i / 8 + frame / 4) % 1;
    const side = i % 2 ? 1 : -1;
    px(g, '#d8f3f8', 17 + side * t * 9, 4 + (t * 2 - 0.6) ** 2 * 8, 1, 2);
  }
  return c;
}

export function duck(flip) {
  const art = bitmap(
    ['.gg....', 'ogg....', '.ww..b.', '.wwbbb.', '..bbbb.'],
    { g: '#3f7d5b', o: '#e59a3c', w: '#f4efe2', b: '#a5856b' },
  );
  const [c, g] = canvas(9, 7);
  if (flip) g.setTransform(-1, 0, 0, 1, 9, 0);
  g.drawImage(art, 1, 1);
  g.setTransform(1, 0, 0, 1, 0, 0);
  outline(c, g);
  return c;
}

export function boat() {
  const [c, g] = canvas(14, 22);
  px(g, '#a0673f', 4, 2, 6, 18);
  px(g, '#a0673f', 3, 5, 8, 13);
  px(g, '#c98d5b', 4, 5, 1, 13);
  px(g, '#6f4630', 5, 5, 4, 13);
  px(g, '#c98d5b', 4, 8, 6, 2);
  px(g, '#c98d5b', 4, 14, 6, 2);
  outline(c, g);
  return c;
}

// --- Small icons for the list, 15 pixels at most ---

export function houseIcon(b) {
  const [c, g] = canvas(15, 14);
  const r = ramp(ROOFS, b.roof);
  const w = ramp(WALLS, b.walls);
  px(g, w[1], 3, 7, 9, 6);
  px(g, w[0], 10, 7, 2, 6);
  for (let i = 0; i < 5; i++) px(g, i === 4 ? r[0] : r[1], 5 - i, 3 + i, 5 + i * 2, 1);
  px(g, r[2], 5, 3, 5, 1);
  px(g, '#7d4b35', 5, 9, 2, 4);
  px(g, '#5d7f9c', 8, 9, 2, 2);
  outline(c, g);
  return c;
}

export function signIcon(trade) {
  const [c, g] = canvas(11, 12);
  px(g, '#fff3d6', 1, 2, 9, 9);
  px(g, '#8a5c3e', 1, 2, 9, 1);
  px(g, INK, 3, 0, 1, 1);
  px(g, INK, 7, 0, 1, 1);
  outline(c, g);
  g.drawImage(bitmap(...(Object.hasOwn(SIGNS, trade) ? SIGNS[trade] : SIGNS.toys)), 3, 5);
  return c;
}

export const flagIcon = () =>
  bitmap(['k.......', 'krrrrrr.', 'krwrrrr.', 'krrrrr..', 'krrrrrr.', 'k.......', 'k.......', 'k.......', 'k.......', 'kk......'], { k: INK, r: '#c4544b', w: '#f5a08f' });

export const undoIcon = () =>
  bitmap(['...k.......', '..kkk......', '.kwkkkkkk..', 'kwwwwwwwwk.', '.kwkkkkkwwk', '..kkk...kwk', '...k....kwk', '.....kkkwwk', '.....kwwwk.', '.....kkkk..'], { k: INK, w: '#8fce6f' });

export const stepIcon = (forward) =>
  bitmap(forward ? ['w.....w', 'www...w', 'wwwww.w', 'wwwww.w', 'www...w', 'w.....w'] : ['w.....w', 'w...www', 'w.wwwww', 'w.wwwww', 'w...www', 'w.....w'], { w: '#fbf3df' });

export const boomIcon = () =>
  bitmap(
    ['.....k.....', 'k...kok...k', 'kok.kok.kok', '.kookookok.', '..koyyyok..', 'kkoyywyyokk', '..koyyyok..', '.kookookok.', 'kok.kok.kok', 'k...kok...k', '.....k.....'],
    { k: INK, o: '#df6f3b', y: '#ffd977', w: '#fffdf4' },
  );

// --- Signs on the architecture page, one for each part ---

const BLOCK_ART = {
  // The web page: a window with a little house in it.
  page: [[
    'kkkkkkkkkkkkkkkk',
    'krkykgkwwwwwwwwk',
    'kkkkkkkkkkkkkkkk',
    'kssssssssssssssk',
    'ksssssrrrsssssck',
    'kssssrrrrrsssssk',
    'ksssrrrrrrrsssck',
    'kssssmmmmmsssssk',
    'kggggmdmwmggggtk',
    'kggggmdmmmgggtttk',
    'kggggggggggggggk',
    'kkkkkkkkkkkkkkkk',
  ], { k: INK, r: '#c4544b', y: '#ffd977', g: '#86b760', w: '#fbf3df', s: '#9fd0e8', c: '#fffdf4', m: '#f2e1bb', d: '#7d4b35', t: '#4a7f43' }],
  // The recorder: a reel of tape, turning.
  recorder: [[
    '..kkkkk..kkkkk..',
    '.kbbbbbk kbbbbbk',
    'kbbkkkbbkbbkkkbbk',
    'kbbkwkbbkbbkwkbbk',
    'kbbkkkbbkbbkkkbbk',
    '.kbbbbbkkkbbbbbk',
    '..kkkkkkkkkkkkk.',
    '..kpppppppppppk.',
    '..kkkkkkkkkkkkk.',
  ], { k: INK, b: '#8d6748', w: '#fbf3df', p: '#dcc9a3' }],
  // The change feed: a pipe with a drop coming out.
  feed: [[
    'kkkk............',
    'kssk............',
    'ksskkkkkkkkkk...',
    'kssssssssssssk..',
    'kslllllllllllsk.',
    'kssssssssssssssk',
    'ksskkkkkkkkkksssk',
    'kssk........kssk',
    'kkkk........kkkk',
    '.............kk.',
    '............kyyk',
    '............kyyk',
    '.............kk.',
  ], { k: INK, s: '#a99c90', l: '#ddd3c5', y: '#ffd977' }],
  // The history files: a stack of pages.
  history: [[
    '....kkkkkkkkk',
    '....kwwwwwwwk',
    '..kkkkkkkkkwk',
    '..kwwwwwwwkwk',
    'kkkkkkkkkwkwk',
    'kwwwwwwwkwkwk',
    'kwlllllwkwkwk',
    'kwwwwwwwkwkkk',
    'kwlllllwkwk..',
    'kwwwwwwwkkk..',
    'kwllllwwk....',
    'kwwwwwwwk....',
    'kkkkkkkkk....',
  ], { k: INK, w: '#fbf3df', l: '#c8b88f' }],
  // The live stream: a little mast, sending.
  stream: [[
    '.y...........y.',
    'y..y.......y..y',
    'y.y..y...y..y.y',
    'y.y.y.kkk.y.y.y',
    'y.y..y.k.y..y.y',
    'y..y...k...y..y',
    '.y.....k.....y.',
    '.......k.......',
    '......kkk......',
    '.....kk.kk.....',
    '....kk...kk....',
  ], { k: INK, y: '#ee6a5f' }],
  // Rewind: two arrows going back.
  rewind: [[
    '....k.....k..',
    '...kk....kk..',
    '..kbk...kbk..',
    '.kbbkkk.kbbkk',
    'kbbbbbbkbbbbk',
    '.kbbkkk.kbbkk',
    '..kbk...kbk..',
    '...kk....kk..',
    '....k.....k..',
  ], { k: INK, b: '#8fb4e6' }],
  // Postgres: a database, as a stack of disks. Not anybody's logo.
  postgres: [[
    '..kkkkkkkkkk..',
    '.kllllllllllk.',
    'kllllllllllllk',
    'kbllllllllllbk',
    'kbbkkkkkkkkbbk',
    'kbbbbbbbbbbbbk',
    'klbbbbbbbbbblk',
    'kbllllllllllbk',
    'kbbkkkkkkkkbbk',
    'kbbbbbbbbbbbbk',
    'klbbbbbbbbbblk',
    'kbllllllllllbk',
    'kbbbbbbbbbbbbk',
    '.kbbbbbbbbbbk.',
    '..kkkkkkkkkk..',
  ], { k: INK, b: '#4f78b1', l: '#86add7' }],
  // Somebody at a keyboard: psql, or the disaster buttons.
  you: [[
    'kkkkkkkkkkkkkk',
    'kddddddddddddk',
    'kdgdddddddddddk',
    'kddgddddddddddk',
    'kdgddggggdddddk',
    'kddddddddddddk',
    'kkkkkkkkkkkkkk',
    '.....kkkk.....',
    '.kkkkkkkkkkkk.',
    'kwkwkwkwkwkwkwk',
    'kkkkkkkkkkkkkk.',
  ], { k: INK, d: '#33273a', g: '#8fce6f', w: '#dcc9a3' }],
};

// blockIcon draws the sign of one part of the diagram, by the name of its block.
export function blockIcon(name) {
  if (name === 'undo') return undoIcon();
  if (name === 'townsfolk') return person({ id: 3, shirt: 'yellow', hair: 'ginger' }, 0, false);
  return bitmap(...BLOCK_ART[name]);
}

// --- The name of the game ---

const LETTERS = {
  U: ['#...#', '#...#', '#...#', '#...#', '#...#', '#...#', '.###.'],
  N: ['#...#', '##..#', '##..#', '#.#.#', '#..##', '#..##', '#...#'],
  D: ['####.', '#...#', '#...#', '#...#', '#...#', '#...#', '####.'],
  O: ['.###.', '#...#', '#...#', '#...#', '#...#', '#...#', '.###.'],
  T: ['#####', '..#..', '..#..', '..#..', '..#..', '..#..', '..#..'],
  W: ['#...#', '#...#', '#...#', '#.#.#', '#.#.#', '##.##', '#...#'],
  // The last letter of UNDO is an arrow going back.
  '<': ['.#.....', '######.', '.#...##', '......#', '......#', '.#...##', '.#####.'],
};

export function drawLogo(c) {
  const word = 'UND< TOWN';
  c.width = [...word].reduce((w, ch) => w + (LETTERS[ch]?.[0].length ?? 2) + 1, 1);
  c.height = 10;
  const g = c.getContext('2d', { willReadFrequently: true });
  let x = 1;
  for (const ch of word) {
    const rows = LETTERS[ch];
    const color = ch === '<' ? '#f08a72' : word.indexOf(ch) < 3 && x < 24 ? '#ffd977' : '#fbf3df';
    rows?.forEach((row, y) => [...row].forEach((p, i) => p === '#' && px(g, color, x + i, y + 1)));
    x += (rows?.[0].length ?? 2) + 1;
  }
}
