// The ground: grass, water, roads and bridges. It only changes when a road does,
// so it is painted once, pixel by pixel, and then reused for every frame.
import { canvas, hash } from './sprites.js';

export const TILE = 16;

const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
const GRASS = ['#7aab57', '#86b760', '#93c26b'].map(rgb);
const TUFT = rgb('#669849');
const FLOWERS = ['#f7f2e3', '#f5d565', '#ec9fb8', '#c3a4df'].map(rgb);
const WATER = ['#3f8cb4', '#4d9dc2', '#5cabcd'].map(rgb);
const SAND = rgb('#dfcd97');
const FOAM = rgb('#a9dbe3');
const PATH = ['#b8936a', '#dcc096', '#e9d3ad'].map(rgb);
const PEBBLE = rgb('#c9aa7e');
const STONE = ['#a99c90', '#cdc1b1', '#ddd3c5'].map(rgb);
const WOOD = ['#6f4a33', '#a97650', '#c3916a'].map(rgb);

// noise gives smooth random hills between 0 and 1.
function noise(x, y, cell, salt) {
  const gx = Math.floor(x / cell);
  const gy = Math.floor(y / cell);
  const ease = (t) => t * t * (3 - 2 * t);
  const fx = ease(x / cell - gx);
  const fy = ease(y / cell - gy);
  const at = (a, b) => hash(a * 157 + b, salt);
  return (at(gx, gy) * (1 - fx) + at(gx + 1, gy) * fx) * (1 - fy) + (at(gx, gy + 1) * (1 - fx) + at(gx + 1, gy + 1) * fx) * fy;
}

// paint returns two canvases: the ground, and the bridges alone, so that a boat
// can pass between them. roads maps "x,y" to a surface.
export function paint(map, roads) {
  const cols = map[0].length;
  const rows = map.length;
  const w = cols * TILE;
  const h = rows * TILE;
  const within = (v, size) => Math.min(Math.max(v, 0), size - 1);
  const isWater = (x, y) => '~#'.includes(map[within(y, rows)][within(x, cols)]);
  const isRoad = (x, y) => roads.has(`${within(x, cols)},${within(y, rows)}`);

  // inside says whether a pixel belongs to an area of tiles whose outer edge is a
  // little uneven and whose corners are round.
  const inside = (is, x, y, inset, round) => {
    const tx = Math.floor(x / TILE);
    const ty = Math.floor(y / TILE);
    if (!is(tx, ty)) return false;
    const ox = x - tx * TILE;
    const oy = y - ty * TILE;
    const left = is(tx - 1, ty) ? 99 : ox - inset - noise(y, tx, 5, 3) * 2;
    const right = is(tx + 1, ty) ? 99 : TILE - 1 - ox - inset - noise(y, tx, 5, 4) * 2;
    const up = is(tx, ty - 1) ? 99 : oy - inset - noise(x, ty, 5, 5) * 2;
    const down = is(tx, ty + 1) ? 99 : TILE - 1 - oy - inset - noise(x, ty, 5, 6) * 2;
    const sx = Math.min(left, right);
    const sy = Math.min(up, down);
    if (sx < 0 || sy < 0) return false;
    return !(sx < round && sy < round && (round - sx) ** 2 + (round - sy) ** 2 > round * round);
  };

  const [ground, g] = canvas(w, h);
  const img = g.createImageData(w, h);
  const set = (x, y, c) => {
    if (x < 0 || y < 0 || x >= w || y >= h) return;
    const i = (y * w + x) * 4;
    [img.data[i], img.data[i + 1], img.data[i + 2]] = c;
    img.data[i + 3] = 255;
  };

  const water = new Uint8Array(w * h);
  const path = new Uint8Array(w * h);
  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      const surface = roads.get(`${x >> 4},${y >> 4}`);
      if (inside(isWater, x, y, 0, 6)) water[y * w + x] = 1;
      if (surface && surface !== 'bridge' && inside(isRoad, x, y, 1, 5)) path[y * w + x] = surface === 'square' ? 2 : 1;
    }
  }
  const at = (mask, x, y) => mask[within(y, h) * w + within(x, w)];

  for (let y = 0; y < h; y++) {
    for (let x = 0; x < w; x++) {
      const r = hash(x * 7 + y * 1013, 1);
      const n = noise(x, y, 46, 1) * 0.7 + noise(x, y, 17, 2) * 0.3 + (r - 0.5) * 0.08;
      let c = GRASS[n < 0.42 ? 0 : n < 0.6 ? 1 : 2];
      if (at(water, x, y)) {
        const shore = [1, 2, 3, 4].find((d) => !at(water, x - d, y) || !at(water, x + d, y) || !at(water, x, y - d) || !at(water, x, y + d));
        c = shore === 1 ? SAND : shore === 2 ? FOAM : shore ? WATER[2] : WATER[noise(x, y, 20, 8) < 0.5 ? 0 : 1];
      }
      const p = at(path, x, y);
      if (p) {
        const edge = !at(path, x - 1, y) || !at(path, x + 1, y) || !at(path, x, y - 1) || !at(path, x, y + 1);
        if (p === 1) c = edge ? PATH[0] : r < 0.05 ? PEBBLE : r > 0.95 ? PATH[2] : PATH[1];
        else {
          const row = Math.floor(y / 6);
          const joint = y % 6 === 0 || (x + (row % 2) * 5) % 10 === 0;
          const slab = hash(Math.floor((x + (row % 2) * 5) / 10) * 91 + row, 12);
          c = edge || joint ? STONE[0] : slab < 0.3 ? STONE[2] : STONE[1];
        }
      }
      set(x, y, c);
    }
  }

  // Tufts and flowers, only where it's still plain grass.
  const plain = (x, y) => [-2, 0, 2, 4].every((d) => !at(water, x + d, y) && !at(path, x + d, y) && !at(water, x, y + d) && !at(path, x, y + d));
  for (let i = 0; i < 1500; i++) {
    const x = Math.floor(hash(i, 31) * w);
    const y = Math.floor(hash(i, 32) * h);
    if (!plain(x, y)) continue;
    if (i % 5 < 3) {
      set(x, y, TUFT);
      set(x + 1, y - 1, TUFT);
      set(x + 2, y, TUFT);
    } else if (noise(x, y, 40, 9) > 0.5) {
      const c = FLOWERS[Math.floor(hash(i, 33) * FLOWERS.length)];
      set(x, y, c);
      set(x + 1, y, c);
      set(x, y + 1, TUFT);
    }
  }
  g.putImageData(img, 0, 0);

  const [bridges, b] = canvas(w, h);
  const fill = (c, ...rect) => {
    b.fillStyle = `rgb(${c.join(' ')})`;
    b.fillRect(...rect);
  };
  for (const [key, surface] of roads) {
    if (surface !== 'bridge') continue;
    const [tx, ty] = key.split(',').map(Number);
    const x = tx * TILE;
    const y = ty * TILE;
    fill(WOOD[1], x, y + 1, TILE, 14);
    for (let i = 0; i < TILE; i += 4) {
      fill(WOOD[0], x + i, y + 1, 1, 14);
      fill(WOOD[2], x + i + 1, y + 3, 1, 10);
    }
    for (const ry of [0, 13]) {
      fill(WOOD[0], x, y + ry, TILE, 3);
      fill(WOOD[2], x, y + ry, TILE, 1);
      fill(WOOD[0], x + 6, y + ry - 2, 3, 4);
      fill(WOOD[2], x + 6, y + ry - 2, 3, 1);
    }
    b.fillStyle = 'rgba(30,50,80,.3)';
    b.fillRect(x, y + 16, TILE, 3);
  }
  return { ground, bridges };
}
