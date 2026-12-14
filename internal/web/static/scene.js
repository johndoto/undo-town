// The living picture of the town. It is told what the tables hold (show, put,
// drop) and animates the difference. Smoke, ducks and daylight are made up here.
// They aren't in the database.
import * as art from './sprites.js';
import { paint, TILE } from './ground.js';
import { Folk } from './folk.js';

const { hash } = art;
const DAY = 6 * 60 * 1000; // a day in town lasts six minutes
const rand = (a, b) => a + Math.random() * (b - a);
const any = (list) => list[Math.floor(Math.random() * list.length)];
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const calm = matchMedia('(prefers-reduced-motion: reduce)').matches;

const DUST = ['#e8dcc4', '#cdbfa6', '#b8a58a', '#f4ecdb'];
const PAINT = ['#fff6c9', '#ffffff', '#ffd977'];
const LEAVES = ['#83b85c', '#57924b', '#c6da7c'];

// The town's day starts at six in the morning.
export const atHour = (h) => (((h + 18) % 24) / 24) * DAY;

// nightAt says how dark it is, from 0 to 1, at a time in milliseconds.
export function nightAt(ms) {
  const p = (ms % DAY) / DAY;
  if (p < 0.58) return 0;
  if (p < 0.68) return (p - 0.58) / 0.1;
  if (p < 0.92) return 1;
  return (1 - p) / 0.08;
}

export class Scene {
  constructor(canvas, mapText) {
    this.map = mapText.trim().split('\n').map((l) => l.trim());
    this.rows = this.map.length;
    this.w = this.map[0].length * TILE;
    this.h = this.rows * TILE;
    this.out = canvas;
    [this.frame, this.g] = art.canvas(this.w, this.h);
    [this.lightMap, this.lg] = art.canvas(this.w, this.h);
    this.clock = () => Date.now(); // decides the hour of the day
    this.night = null; // how dark it is now, from 0 to 1

    this.buildings = new Map(); // id -> { row, born, dying }
    this.trees = new Map(); // id -> { row, born, dying }
    this.shops = new Map(); // building id -> row
    this.roads = new Map(); // "x,y" -> surface
    this.roadsChanged = true;
    this.folk = new Folk(this);
    this.particles = [];
    this.pings = [];
    this.items = [];
    this.selected = null; // { table, id, home } of the row that is being looked into

    this.lamps = [];
    this.plots = [];
    this.map.forEach((line, y) =>
      [...line].forEach((ch, x) => {
        if (ch === 'L') this.lamps.push([x, y]);
        if (ch === 'F') this.fountain = [x, y];
        if (ch === 'H') this.plots.push([x, y, 2]);
        if (ch === 'T') this.plots.push([x, y, 4]);
      }),
    );
    this.lampArt = art.lamp();
    this.fountainArt = [0, 1, 2, 3].map(art.fountain);
    this.duckArt = [art.duck(false), art.duck(true)];
    this.ducks = [0, 1, 2].map((i) => ({ x: 50 + i * 16, y: [197, 206, 214][i], vx: [2.6, -1.7, 2.1][i] }));
    this.boat = { y: 60, art: art.boat() };
    this.glow = makeGlow();
    this.lot = makeLot();
    this.cloud = makeCloud();

    this.last = performance.now();
    const loop = (now) => {
      this.step(now);
      requestAnimationFrame(loop);
    };
    requestAnimationFrame(loop);
  }

  // --- What the tables hold ---

  // show makes the picture match a full set of tables: { name: Map(key -> row) }.
  // With quiet set nothing is animated. With settled set the people are left out of
  // the animation: whoever is new was already here, and doesn't come walking in.
  show(tables, quiet = false, settled = quiet) {
    const held = {
      roads: [...this.roads].map(([k, surface]) => [k, { x: k.split(',')[0], y: k.split(',')[1], surface }]),
      shops: [...this.shops.values()].map((r) => [r.id, r]),
    };
    for (const [name, actors] of [['buildings', this.buildings], ['trees', this.trees], ['people', this.folk.all]]) {
      held[name] = [...actors].filter(([, a]) => !a.dying).map(([k, a]) => [k, a.row]);
    }
    for (const name of ['roads', 'buildings', 'shops', 'trees', 'people']) {
      const want = tables[name] ?? new Map();
      for (const [key, row] of held[name]) if (!want.has(key)) this.drop(name, row, name === 'people' ? settled : quiet);
      for (const row of want.values()) this.put(name, row, name === 'people' ? settled : quiet);
    }
    // What people were saying belongs to another time.
    if (settled) this.folk.bubbles = [];
    if (!quiet) return;
    // Whatever was still falling, sinking or on its way has to be done with it too.
    const past = performance.now() - 9999;
    for (const actors of [this.buildings, this.trees, this.folk.all]) {
      for (const a of actors.values()) {
        if (a.dying) a.dying = Math.min(a.dying, past);
        else a.born = Math.min(a.born, past);
      }
    }
  }

  put(table, row, quiet = false) {
    const now = performance.now();
    const delay = quiet ? -9999 : this.ripple(now);
    switch (table) {
      case 'roads': {
        const key = `${row.x},${row.y}`;
        if (this.roads.get(key) !== row.surface) this.roadsChanged = true;
        this.roads.set(key, row.surface);
        break;
      }
      case 'shops': {
        for (const [at, shop] of this.shops) if (shop.id === row.id && at !== row.building_id) this.shops.delete(at);
        const changed = !same(this.shops.get(row.building_id), row);
        this.shops.set(row.building_id, row);
        if (!quiet && changed) this.pingBuilding(row.building_id, '#ffd977');
        break;
      }
      case 'buildings': {
        const a = this.buildings.get(row.id);
        if (!a || a.dying) this.buildings.set(row.id, { row, born: now + delay });
        else if (quiet) Object.assign(a, { row, next: null });
        else if (!same(a.next ?? a.row, row)) Object.assign(a, { next: row, nextAt: now + delay });
        break;
      }
      case 'trees': {
        const a = this.trees.get(row.id);
        if (!a || a.dying) this.trees.set(row.id, { row, born: now + delay });
        else {
          if (!quiet && a.row.size !== row.size) {
            a.born = now - 120;
            this.ping(row.x * TILE + 8, row.y * TILE + 4, 22, '#d8f2a0');
          }
          a.row = row;
        }
        break;
      }
      case 'people':
        this.folk.put(row, quiet, now);
    }
  }

  drop(table, row, quiet = false) {
    const now = performance.now();
    const when = quiet ? now - 9999 : now + this.ripple(now);
    if (table === 'roads') {
      this.roads.delete(`${row.x},${row.y}`);
      this.roadsChanged = true;
    } else if (table === 'shops') {
      for (const [at, shop] of this.shops) if (shop.id === row.id) this.shops.delete(at);
      if (!quiet) this.pingBuilding(row.building_id, '#c9bfd8');
    } else {
      const actors = { buildings: this.buildings, trees: this.trees, people: this.folk.all }[table];
      const a = actors?.get(row.id);
      if (a && !a.dying) a.dying = when;
    }
  }

  // ripple spreads out things that happen in the same instant, so that a disaster
  // rolls through the town instead of happening in one blink.
  ripple(now) {
    if (now - (this.burstAt ?? -1e9) > 60) this.burst = 0;
    this.burstAt = now;
    this.burst += 1;
    return this.burst < 4 ? 0 : Math.min(this.burst * 26, 1400) * rand(0.6, 1.1);
  }

  // --- Marks and dust ---

  ping(x, y, size, color = '#ffffff') {
    this.pings.push({ x, y, size, color, at: performance.now() });
    if (this.pings.length > 60) this.pings.shift();
  }

  pingBuilding(id, color) {
    const b = this.buildings.get(id)?.row;
    if (b) this.ping(b.x * TILE + (b.kind === 'townhall' ? 32 : 16), b.y * TILE + 2, b.kind === 'townhall' ? 72 : 42, color);
  }

  // point draws attention to a row, for example when the list is pointed at.
  point(table, row) {
    if (table === 'buildings') this.ping(row.x * TILE + (row.kind === 'townhall' ? 32 : 16), row.y * TILE + 2, row.kind === 'townhall' ? 72 : 42);
    else if (table === 'shops') this.pingBuilding(row.building_id);
    else if (table === 'trees' || table === 'roads') this.ping(row.x * TILE + 8, row.y * TILE + 4, 24);
    else if (table === 'people') {
      const p = this.folk.all.get(row.id);
      if (p && p.state !== 'home') this.ping(p.x, p.y - 5, 18);
      else this.pingBuilding(row.home_id);
    }
  }

  puff(x, y, n, colors, spread = 12, up = 14) {
    if (calm) return;
    for (let i = 0; i < n; i++) {
      this.particles.push({
        x: x + rand(-spread, spread), y: y + rand(-3, 3), vx: rand(-14, 14), vy: rand(-up, -2),
        life: rand(0.4, 1), size: any([1, 2, 2, 3]), color: any(colors),
      });
    }
  }

  // --- Every frame ---

  step(now) {
    const dt = Math.min((now - this.last) / 1000, 0.1);
    this.last = now;
    // Dragging the slider runs through days in no time. The light follows at its own
    // pace, so that the picture never flickers.
    const want = nightAt(this.clock());
    this.night ??= want;
    this.night += Math.min(Math.max(want - this.night, -dt * 1.6), dt * 1.6);
    const { night } = this;
    if (this.roadsChanged) {
      this.roadsChanged = false;
      Object.assign(this, paint(this.map, this.roads));
    }
    this.advance(now, dt, night);
    this.draw(now, night);
  }

  // advance moves everything along and clears out what has finished.
  advance(now, dt, night) {
    for (const [id, a] of this.buildings) {
      const half = a.row.kind === 'townhall' ? 32 : 16;
      const [x, y] = [a.row.x * TILE + half, a.row.y * TILE + TILE];
      if (a.next && now > a.nextAt) {
        const was = a.row;
        Object.assign(a, { row: a.next, next: null });
        this.puff(x, y - 26, 10, was.roof !== a.row.roof || was.walls !== a.row.walls ? PAINT : DUST, 14, 8);
        this.pingBuilding(id);
      }
      if (!a.landed && now > a.born + 260) {
        a.landed = true;
        if (now < a.born + 2000) this.puff(x, y, 16, DUST, half);
      }
      if (a.dying && now > a.dying && now < a.dying + 750 && Math.random() < 0.5) this.puff(x, y - 2, 3, DUST, half, 24);
      if (a.dying && now > a.dying + 750) this.buildings.delete(id);
    }
    for (const [id, a] of this.trees) {
      if (a.dying && now > a.dying) {
        if (now < a.dying + 1000) this.puff(a.row.x * TILE + 8, a.row.y * TILE, 8, LEAVES, 7);
        this.trees.delete(id);
      }
    }
    this.folk.move(dt, night, now);
    for (const p of this.particles) {
      p.x += p.vx * dt;
      p.y += p.vy * dt;
      p.vy += 16 * dt;
      p.life -= dt;
    }
    this.particles = this.particles.filter((p) => p.life > 0);
    this.pings = this.pings.filter((p) => now - p.at < 1300);
    for (const d of this.ducks) {
      d.x += d.vx * dt;
      if (d.x < 44 || d.x > 92) d.vx *= -1;
      d.x = Math.min(Math.max(d.x, 44), 92);
    }
    this.boat.y = (this.boat.y + 7 * dt) % (this.h + 60);

    this.homes = new Map(); // building id -> how many live there
    for (const { row } of this.folk.all.values()) this.homes.set(row.home_id, (this.homes.get(row.home_id) ?? 0) + 1);
  }

  draw(now, night) {
    const { g } = this;
    g.drawImage(this.ground, 0, 0);
    this.drawWater(now);
    g.drawImage(this.bridges, 0, 0);

    const taken = new Set();
    for (const a of this.buildings.values()) if (now > a.born) taken.add(`${a.row.x},${a.row.y}`);
    for (const [x, y, wide] of this.plots) {
      if (!taken.has(`${x},${y}`)) for (let i = 0; i < wide; i += 2) g.drawImage(this.lot, (x + i) * TILE, y * TILE - 2);
    }

    // Everything that stands up, from back to front.
    this.items = [];
    for (const a of this.buildings.values()) this.addBuilding(a, now);
    for (const a of this.trees.values()) this.addTree(a, now);
    for (const p of this.folk.all.values()) this.addPerson(p, now);
    for (const [x, y] of this.lamps) this.items.push({ z: y * TILE + 14, image: this.lampArt, x: x * TILE + 4, y: y * TILE - 8 });
    if (this.fountain) {
      const [x, y] = this.fountain;
      this.items.push({ z: y * TILE + 15, image: this.fountainArt[Math.floor(now / 140) % 4], x: x * TILE - 9, y: y * TILE - 10 });
    }
    this.items.sort((a, b) => a.z - b.z);
    g.fillStyle = 'rgba(40,52,62,.22)';
    for (const it of this.items) if (it.shadow) g.fillRect(...it.shadow);
    for (const it of this.items) blit(g, it);
    for (const it of this.items) if (it.art?.blades || it.art?.flag) this.drawMoving(it, now);

    this.drawSmoke(now);
    for (const p of this.particles) {
      g.globalAlpha = Math.min(1, p.life * 3);
      g.fillStyle = p.color;
      g.fillRect(Math.round(p.x), Math.round(p.y), p.size, p.size);
    }
    g.globalAlpha = 1;
    this.drawSky(now, night);
    if (night > 0.05) this.drawNightLights(now, night);
    for (const b of this.folk.bubbles) this.drawBubble(b, now);
    for (const p of this.pings) this.drawPing(p, now);
    this.drawSelected(now);

    // Scale up by a whole number, so that every pixel stays square and crisp. The
    // browser does the last bit of fitting.
    const { out } = this;
    const k = Math.max(1, Math.min(6, Math.ceil((out.clientWidth * devicePixelRatio) / this.w)));
    if (out.width !== this.w * k) {
      out.width = this.w * k;
      out.height = this.h * k;
    }
    const o = out.getContext('2d');
    o.imageSmoothingEnabled = false;
    o.drawImage(this.frame, 0, 0, out.width, out.height);
  }

  // --- Things that stand up ---

  addBuilding(a, now) {
    const b = a.row;
    const age = now - a.born;
    if (age < 0) return;
    const shop = this.shops.get(b.id);
    const s = art.building(b, shop);
    const ground = b.y * TILE + TILE - 1;
    let [dx, dy, cut] = [0, 0, 0];
    if (age < 420) { // falls from the sky and bounces once
      const t = age / 420;
      dy = t < 0.62 ? -46 * (1 - (t / 0.62) ** 2) : -5 * Math.sin(((t - 0.62) / 0.38) * Math.PI);
    }
    if (a.dying && now > a.dying) { // sinks into the ground, shaking
      const t = Math.min((now - a.dying) / 750, 1);
      cut = Math.round(t * t * (art.BASE - s.top + 4));
      dx = calm ? 0 : Math.round(Math.sin(now / 22) * 1.6);
    }
    const busy = this.homes.get(b.id) > 0 || b.kind === 'townhall' || b.kind === 'windmill' || shop?.is_open === 't';
    this.items.push({
      z: ground, image: s.image, x: b.x * TILE - art.PAD + dx, y: Math.round(ground - art.BASE + dy), cut, art: s,
      table: 'buildings', row: b,
      lit: busy && !cut ? s.lights.filter((_, i) => hash(Number(b.id) * 13 + i, 51) < 0.75) : [],
      shadow: cut || dy < -1 ? null : [b.x * TILE + s.width - 1, ground - 9, 5, 9],
      box: [b.x * TILE + 1, ground - (art.BASE - s.top), s.width - 2, art.BASE - s.top],
    });
  }

  addTree(a, now) {
    const t = a.row;
    const age = now - a.born;
    if (age < 0) return;
    const size = Math.min(Number(t.size) || 1, 3);
    const x = t.x * TILE + 8 + Math.round(hash(t.id, 62) * 6 - 3);
    const y = t.y * TILE + 13 + Math.round(hash(t.id, 63) * 5 - 2);
    this.items.push({
      z: y, image: art.tree(t.kind, t.size, Math.floor(hash(t.id, 61) * 4)), x: x - 14, y: y - 35, table: 'trees', row: t,
      scale: age < 350 ? 0.4 + 0.65 * Math.sin((age / 350) * 1.97) : 1,
      sway: calm ? 0 : Math.round(Math.sin(now / 1100 + t.x * 0.9) * 0.6),
      shadow: [x - 2 - size * 2, y - 1, 5 + size * 4, size > 1 ? 3 : 2],
      box: [x - 4 - size * 2, y - 10 - size * 7, 8 + size * 4, 10 + size * 7],
    });
  }

  addPerson(p, now) {
    if (p.state === 'home') return;
    const step = p.state === 'walk' && !this.folk.still ? 1 + (Math.floor(now / 170 + Number(p.row.id)) % 2) : 0;
    const hop = now - p.born < 300 ? Math.round(Math.sin(((now - p.born) / 300) * Math.PI) * 5) : 0;
    const [x, y] = [Math.round(p.x), Math.round(p.y)];
    this.items.push({
      z: y, image: art.person(p.row, step, p.left), x: x - 5, y: y - 13 - hop, table: 'people', row: p.row,
      shadow: [x - 3, y - 1, 6, 2], box: [x - 5, y - 14, 10, 15],
    });
  }

  // drawMoving adds windmill blades, the flag and the hands of the clock.
  drawMoving(it, now) {
    if (it.cut) return;
    const { g } = this;
    const dot = (color, x, y, w = 1, h = 1) => {
      g.fillStyle = color;
      g.fillRect(Math.round(x), Math.round(y), w, h);
    };
    const { blades, flag, clock } = it.art;
    if (blades) {
      const [cx, cy] = [it.x + blades[0], it.y + blades[1]];
      for (let i = 0; i < 4; i++) {
        const a = now / (calm ? 9000 : 1500) + (i * Math.PI) / 2;
        const [c, n] = [Math.cos(a), Math.sin(a)];
        for (let d = 2; d < 19; d++) {
          dot('#6f4a33', cx + c * d, cy + n * d);
          if (d > 5) for (let k = 1; k < 4; k++) dot(d % 4 === 1 ? '#cbb999' : '#fbf3df', cx + c * d - n * k, cy + n * d + c * k);
        }
      }
      dot('#3a2b38', cx - 1, cy - 1, 3, 3);
    }
    if (flag) {
      const [fx, fy] = [it.x + flag[0], it.y + flag[1]];
      dot('#4b4658', fx, fy - 11, 1, 12);
      for (let i = 0; i < 9; i++) dot(i % 4 < 2 ? '#e0655a' : '#f6ecd6', fx + 1 + i, fy - 11 + Math.round(Math.sin(now / 170 - i * 0.8) * 0.9), 1, 5);
    }
    if (clock) { // shows the hour of the town's own short day
      const [cx, cy] = [it.x + clock[0] - 0.5, it.y + clock[1] - 0.5];
      const turn = ((this.clock() % DAY) / DAY + 0.25) * Math.PI * 4; // the hour hand goes round twice a day
      for (let d = 0; d < 3; d++) dot('#3a2b38', cx + Math.sin(turn) * d, cy - Math.cos(turn) * d);
      for (let d = 0; d < 4; d++) dot('#8a5560', cx + Math.sin(turn * 12) * d, cy - Math.cos(turn * 12) * d);
    }
  }

  drawWater(now) {
    const { g } = this;
    g.fillStyle = 'rgba(222,244,248,.75)';
    for (let i = 0; i < 46; i++) { // the river runs down
      const y = Math.floor((hash(i, 71) * this.h + now / 130) % this.h);
      const x = Math.floor((30 + hash(i, 72) * 5) * TILE);
      const len = 2 + Math.floor(hash(i, 73) * 4);
      if (Math.sin(now / 600 + i) > -0.2 && this.isWater(x - 5, y) && this.isWater(x + len + 5, y)) g.fillRect(x, y, len, 1);
    }
    for (let i = 0; i < 12; i++) { // the pond twinkles
      const x = 34 + Math.floor(hash(i, 74) * 74);
      const y = 180 + Math.floor(hash(i, 75) * 42);
      if (Math.sin(now / 700 + i * 2) > 0.2 && this.isWater(x - 5, y - 4) && this.isWater(x + 8, y + 5)) g.fillRect(x, y, 3, 1);
    }
    for (const d of this.ducks) g.drawImage(this.duckArt[d.vx > 0 ? 1 : 0], Math.round(d.x), Math.round(d.y + Math.sin(now / 500 + d.y) * 0.7));
    const y = this.boat.y - 30;
    const row = Math.min(Math.max(Math.floor((y + 10) / TILE), 0), this.rows - 1);
    const want = (Math.max(this.map[row].lastIndexOf('~'), this.map[row].lastIndexOf('#')) - 2) * TILE + 17; // the river, not the pond
    this.boat.x = (this.boat.x ?? want) + (want - (this.boat.x ?? want)) * 0.02;
    g.drawImage(this.boat.art, Math.round(this.boat.x), Math.round(y));
  }

  isWater(x, y) {
    return '~#'.includes(this.map[Math.floor(y / TILE)]?.[Math.floor(x / TILE)] ?? ' ');
  }

  drawSmoke(now) {
    const { g } = this;
    g.fillStyle = '#f5f1ea';
    for (const it of this.items) {
      if (!it.art?.chimney || it.cut || !(this.homes.get(it.row.id) > 0) || hash(it.row.id, 81) < 0.35) continue;
      const [cx, cy] = [it.x + it.art.chimney[0], it.y + it.art.chimney[1]];
      for (let i = 0; i < 5; i++) {
        const t = (now / 3800 + i / 5 + hash(it.row.id, 82)) % 1;
        const size = 1 + Math.floor(t * 4);
        g.globalAlpha = 0.6 * (1 - t);
        g.fillRect(Math.round(cx + Math.sin(t * 5 + i) * 2 + t * 8), Math.round(cy - t * 20), size, size);
      }
    }
    g.globalAlpha = 1;
  }

  // --- Light ---

  // drawSky lays cloud shadows and the colour of the hour over the town.
  drawSky(now, night) {
    const { g } = this;
    if (night < 0.6) {
      g.globalAlpha = 0.1 * (1 - night);
      for (let i = 0; i < 3; i++) g.drawImage(this.cloud, Math.round(((now / 110 + i * 310) % (this.w + 260)) - 200), 20 + i * 110);
      g.globalAlpha = 1;
    }
    if (night <= 0) return;
    const mix = (from, to) => from + (to - from) * night;
    const dusk = Math.sin(night * Math.PI); // warm halfway, then blue
    g.globalCompositeOperation = 'multiply';
    g.fillStyle = `rgb(${mix(255, 92) + dusk * 50} ${mix(255, 108) + dusk * 6} ${mix(255, 178) - dusk * 24})`;
    g.fillRect(0, 0, this.w, this.h);
    g.globalCompositeOperation = 'source-over';
  }

  drawNightLights(now, night) {
    const { g, lg } = this;
    // Light that is hidden behind something must stay hidden, so whatever stands
    // in front is cut out of the light as it is drawn.
    lg.clearRect(0, 0, this.w, this.h);
    for (const it of this.items) {
      lg.globalCompositeOperation = 'destination-out';
      blit(lg, it);
      lg.globalCompositeOperation = 'source-over';
      it.lit?.forEach(([x, y, w, h], i) => {
        if (night < 0.2 + hash(Number(it.row.id) * 7 + i, 52) * 0.6) return; // not all at once
        lg.fillStyle = '#ffd772';
        lg.fillRect(it.x + x, it.y + y, w, h);
        lg.fillStyle = '#fff2b8';
        lg.fillRect(it.x + x, it.y + y, Math.ceil(w / 2), Math.ceil(h / 2));
        lg.fillStyle = '#b98a4e';
        if (w >= 5) lg.fillRect(it.x + x + Math.floor(w / 2), it.y + y, 1, h);
      });
    }
    g.drawImage(this.lightMap, 0, 0);
    g.globalCompositeOperation = 'lighter';
    g.globalAlpha = night * 0.75;
    for (const [x, y] of this.lamps) g.drawImage(this.glow, x * TILE + 8 - 32, y * TILE - 2 - 28);
    g.globalAlpha = night * 0.28;
    for (const it of this.items) for (const [x, y] of it.lit ?? []) g.drawImage(this.glow, it.x + x - 13, it.y + y - 12, 32, 32);
    g.globalCompositeOperation = 'source-over';
    g.fillStyle = '#e9ff9c';
    for (let i = 0; i < 26; i++) { // fireflies
      const on = Math.sin(now / 700 + i * 1.7);
      if (on < 0.1) continue;
      g.globalAlpha = on * night;
      g.fillRect(Math.round(hash(i, 91) * this.w + Math.sin(now / 2300 + i) * 14), Math.round(hash(i, 92) * this.h + Math.cos(now / 1900 + i * 2) * 9), 1, 1);
    }
    g.globalAlpha = 1;
  }

  // --- On top of everything ---

  drawBubble({ who, mood, at }, now) {
    const age = now - at;
    if (age < 0) return;
    let { x, y } = who;
    if (who.state === 'home') {
      const home = this.buildings.get(who.row.home_id)?.row;
      if (!home) return;
      [x, y] = [home.x * TILE + 16, home.y * TILE - 14];
    }
    const rise = age < 160 ? (1 - age / 160) * 5 : 0;
    this.g.globalAlpha = Math.max(0, Math.min(1, (4200 - age) / 300));
    this.g.drawImage(art.bubble(mood), Math.round(x - 5), Math.round(y - 27 + rise));
    this.g.globalAlpha = 1;
  }

  // drawSelected keeps corners around the row that is being looked into. Somebody who
  // is indoors is wherever their house is.
  drawSelected(now) {
    if (!this.selected) return;
    const { table, id, home } = this.selected;
    const find = (t, i) => this.items.find((it) => it.table === t && it.row.id === i && !it.cut);
    const it = find(table, id) ?? (home && find('buildings', home));
    if (!it) return;
    const [x, y, w, h] = it.box;
    const air = 4 + (calm ? 0 : Math.round(Math.sin(now / 260)));
    this.corners(x + w / 2, y + h / 2, w / 2 + air, h / 2 + air, '#ffd977');
  }

  // A ping is four corners that close in on a spot.
  drawPing(p, now) {
    const t = Math.max(0, now - p.at) / 1300;
    const { g } = this;
    const half = Math.round(p.size / 2 + (1 - Math.min(t * 4, 1)) * 10);
    const cy = p.y - Math.round(p.size / 5);
    g.globalAlpha = t < 0.7 ? 1 : Math.max(0, (1 - t) / 0.3);
    this.corners(p.x, cy, half, half, p.color);
    g.globalAlpha = 1;
  }

  corners(cx, cy, halfW, halfH, light) {
    const { g } = this;
    for (const [sx, sy] of [[-1, -1], [1, -1], [-1, 1], [1, 1]]) {
      const x = Math.round(cx + sx * halfW);
      const y = Math.round(cy + sy * halfH);
      for (const [color, o] of [['#3a2b38', 1], [light, 0]]) {
        g.fillStyle = color;
        g.fillRect(x - (sx > 0 ? 4 : 0) + o, y + o, 5, 1);
        g.fillRect(x + o, y - (sy > 0 ? 4 : 0) + o, 1, 5);
      }
    }
  }

  // at finds what is under a point of the canvas, given in page pixels.
  at(px, py) {
    const x = (px / this.out.clientWidth) * this.w;
    const y = (py / this.out.clientHeight) * this.h;
    return this.items.findLast(({ box, cut }) => box && !cut && x >= box[0] && y >= box[1] && x < box[0] + box[2] && y < box[1] + box[3]);
  }
}

function blit(g, it) {
  const { image, x, y } = it;
  if (it.cut) {
    // Sinking into the ground: the bottom part is already gone.
    const h = art.BASE + 1 - it.cut;
    if (h > 0) g.drawImage(image, 0, 0, image.width, h, x, y + it.cut, image.width, h);
  } else if (it.scale !== undefined && it.scale !== 1) {
    const w = Math.round(image.width * it.scale);
    const h = Math.round(image.height * it.scale);
    g.drawImage(image, x + Math.round((image.width - w) / 2), y + image.height - h, w, h);
  } else if (it.sway) {
    const crown = image.height - 10; // only the crown moves, not the trunk
    g.drawImage(image, 0, 0, image.width, crown, x + it.sway, y, image.width, crown);
    g.drawImage(image, 0, crown, image.width, 10, x, y + crown, image.width, 10);
  } else {
    g.drawImage(image, x, y);
  }
}

// makeGlow draws a pool of light in a few flat rings, not a smooth fade, to match
// the pixels around it.
function makeGlow() {
  const [c, g] = art.canvas(64, 64);
  for (let i = 6; i > 0; i--) {
    g.fillStyle = `rgba(255,190,96,${0.04 + (6 - i) * 0.022})`;
    const r = i * 5;
    for (let y = -r; y <= r; y++) {
      const half = Math.round(Math.sqrt(r * r - y * y));
      g.fillRect(32 - half, 32 + y, half * 2, 1);
    }
  }
  return c;
}

// makeCloud draws the shadow of a cloud: a row of overlapping discs.
function makeCloud() {
  const [c, g] = art.canvas(170, 80);
  g.fillStyle = '#243c54';
  for (const [cx, cy, r] of [[26, 48, 20], [58, 36, 30], [98, 40, 34], [138, 50, 22], [78, 56, 22], [116, 58, 20]]) {
    for (let y = -r; y <= r; y++) {
      const half = Math.round(Math.sqrt(r * r - y * y));
      g.fillRect(cx - half, cy + y, half * 2, 1);
    }
  }
  return c;
}

// makeLot draws an empty plot: bare earth, a few weeds and a stake at each corner.
function makeLot() {
  const [c, g] = art.canvas(32, 18);
  for (let y = 3; y < 16; y++) {
    const inset = y < 5 || y > 13 ? 3 : 2;
    for (let x = inset; x < 32 - inset; x++) {
      const n = hash(x * 5 + y * 77, 3);
      g.fillStyle = n < 0.12 ? '#8f7049' : n > 0.9 ? '#c2a273' : '#ab8a5c';
      g.fillRect(x, y, 1, 1);
    }
  }
  for (const [x, y] of [[2, 3], [28, 3], [2, 13], [28, 13]]) {
    g.fillStyle = '#6f4a33';
    g.fillRect(x, y - 3, 2, 5);
    g.fillStyle = '#e8d9b8';
    g.fillRect(x, y - 3, 2, 1);
  }
  g.fillStyle = '#6f9b4c';
  for (const [x, y] of [[9, 8], [20, 6], [15, 12], [24, 11]]) {
    g.fillRect(x, y, 1, 2);
    g.fillRect(x + 1, y + 1, 1, 1);
  }
  return c;
}
