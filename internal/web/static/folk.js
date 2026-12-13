// The people in the streets. The database says who lives where and how they feel.
// Where they are walking right now is made up here.
import { hash } from './sprites.js';
import { TILE } from './ground.js';

const rand = (a, b) => a + Math.random() * (b - a);
const any = (list) => list[Math.floor(Math.random() * list.length)];
const parse = (tile) => tile.split(',').map(Number);

// A walker is { row, state, tile, x, y, path, until, ... }, where state is one of
//   home   indoors and out of sight
//   walk   following path, a list of tiles
//   idle   standing around until a certain time
export class Folk {
  // town is the scene. Only its roads, buildings, shops and fountain are used.
  constructor(town) {
    this.town = town;
    this.all = new Map(); // person id -> walker
    this.bubbles = [];
    this.still = false; // while the townsfolk are paused, everybody stands where they are
  }

  put(row, quiet, now) {
    const p = this.all.get(row.id);
    if (!p || p.dying) {
      this.all.set(row.id, this.arrive(row, quiet, now));
      return;
    }
    const was = p.row;
    p.row = row;
    if (quiet) return;
    if (was.home_id !== row.home_id) {
      if (row.home_id === null) {
        this.evict(p, now);
      } else {
        this.say(p, 'happy', now);
        if (p.state === 'home') this.stepOut(p, was.home_id, now);
        this.walkTo(p, this.doorOf(row.home_id), 'home');
      }
    } else if (was.mood !== row.mood) {
      this.say(p, row.mood, now);
    }
  }

  arrive(row, quiet, now) {
    const p = {
      row, path: [], state: 'idle', left: false, born: quiet ? 0 : now,
      lane: [hash(row.id, 41) * 9 - 4.5, hash(row.id, 42) * 8 - 3], // so people don't walk inside each other
      pace: 13 + hash(row.id, 43) * 9,
    };
    const { roads } = this.town;
    const door = this.doorOf(row.home_id);
    // While the townsfolk are paused nobody can walk in from the edge of town, so people
    // who come back (an Undo, say) are placed the way a freshly opened page places them.
    const placed = quiet || this.still;
    if (placed && door && Math.random() < 0.4) {
      p.state = 'home';
      p.until = now + rand(1000, 30000);
      p.tile = door;
    } else {
      // Newcomers come in over the main roads. When the page opens, people are anywhere.
      const gates = ['0,5', '39,5', '0,21', '39,21'].filter((t) => roads.has(t));
      const streets = [...roads.keys()].filter((t) => this.walkable(t));
      p.tile = (placed || !gates.length ? any(streets) : any(gates)) ?? door ?? '18,14';
      p.until = now + rand(0, 4000);
      if (!placed) this.walkTo(p, door, 'home');
    }
    [p.x, p.y] = this.spot(p, p.tile);
    return p;
  }

  // spot is where this person stands on a tile.
  spot(p, tile) {
    const [x, y] = parse(tile);
    return [x * TILE + 8 + p.lane[0], y * TILE + 10 + p.lane[1]];
  }

  // doorOf finds the bit of road in front of a building.
  doorOf(id) {
    const b = id != null && this.town.buildings.get(id);
    if (!b || b.dying) return null;
    const x = Number(b.row.x) + (b.row.kind === 'townhall' ? 1 : 0);
    const y = Number(b.row.y) + 1;
    return [`${x},${y}`, `${x + 1},${y}`, `${x + 1},${y + 1}`].find((t) => this.town.roads.has(t)) ?? null;
  }

  walkable(tile) {
    const { roads, fountain } = this.town;
    if (!roads.has(tile)) return false;
    const [x, y] = parse(tile);
    return !fountain || y !== fountain[1] || Math.abs(x - fountain[0]) > 1;
  }

  // route finds the shortest way along the roads that exist right now.
  route(from, to) {
    if (!to || !this.town.roads.has(from) || !this.walkable(to)) return null;
    const came = new Map([[from, null]]);
    const queue = [from];
    for (const t of queue) {
      if (t === to) {
        const path = [];
        for (let s = to; s; s = came.get(s)) path.unshift(s);
        return path.slice(1);
      }
      const [x, y] = parse(t);
      const next = [`${x + 1},${y}`, `${x},${y + 1}`, `${x - 1},${y}`, `${x},${y - 1}`];
      if (Math.random() < 0.5) next.reverse();
      for (const n of next) {
        if (!came.has(n) && this.walkable(n)) {
          came.set(n, t);
          queue.push(n);
        }
      }
    }
    return null;
  }

  walkTo(p, to, then) {
    const path = this.route(p.tile, to);
    if (!path) return false;
    Object.assign(p, { path, then, state: 'walk' });
    return true;
  }

  stepOut(p, homeId, now) {
    p.tile = this.doorOf(homeId) ?? p.tile;
    [p.x, p.y] = this.spot(p, p.tile);
    p.state = 'idle';
    p.until = now + 200;
    p.born = now; // a little hop
  }

  evict(p, now) {
    if (p.state === 'home') this.stepOut(p, null, now);
    p.state = 'idle';
    p.until = now + rand(3000, 9000);
    this.say(p, 'lost', now + rand(0, 900));
  }

  // wander picks the next thing to do for somebody who is standing around.
  wander(p, night, now) {
    const home = this.doorOf(p.row.home_id);
    if (home && Math.random() < (night > 0.5 ? 0.85 : 0.35) && this.walkTo(p, home, 'home')) return;
    if (!home && Math.random() < 0.4) this.say(p, 'lost', now);
    const open = [...this.town.shops.values()].filter((s) => s.is_open !== 'f');
    let goal;
    if (open.length && Math.random() < 0.45) goal = this.doorOf(any(open).building_id);
    else if (Math.random() < 0.4) goal = `${15 + Math.floor(rand(0, 7))},${any([11, 13])}`; // the square
    goal ??= any([...this.town.roads.keys()]);
    if (!this.walkTo(p, goal, 'idle')) p.until = now + rand(3000, 8000);
  }

  move(dt, night, now) {
    for (const [id, p] of this.all) {
      if (p.dying && now > p.dying) {
        if (p.state !== 'home' && now < p.dying + 1000) this.town.puff(p.x, p.y - 4, 5, ['#ffffff', '#e8dcf4'], 4);
        this.all.delete(id);
      } else if (!this.still) {
        this.moveOne(p, dt, night, now);
      }
    }
    this.bubbles = this.bubbles.filter((b) => now - b.at < 4200 && this.all.has(b.who.row.id));
  }

  moveOne(p, dt, night, now) {
    if (p.state === 'home') {
      if (now < p.until) return;
      if (night > 0.5 && Math.random() < 0.8) p.until = now + rand(8000, 30000);
      else this.stepOut(p, p.row.home_id, now);
      return;
    }
    if (p.state === 'idle') {
      if (now > p.until) this.wander(p, night, now);
      return;
    }
    const next = p.path[0];
    if (!next) {
      p.state = p.then === 'home' ? 'home' : 'idle';
      p.until = now + (p.state === 'home' ? rand(10000, 45000) : rand(2500, 11000));
      return;
    }
    if (!this.town.roads.has(next)) { // the road has gone from under their feet
      p.state = 'idle';
      p.until = now + rand(1000, 4000);
      return;
    }
    const [tx, ty] = this.spot(p, next);
    const [dx, dy] = [tx - p.x, ty - p.y];
    const distance = Math.hypot(dx, dy);
    const stride = p.pace * dt;
    if (Math.abs(dx) > 1) p.left = dx < 0;
    if (distance <= stride) {
      [p.x, p.y] = [tx, ty];
      p.tile = next;
      p.path.shift();
    } else {
      p.x += (dx / distance) * stride;
      p.y += (dy / distance) * stride;
    }
  }

  say(p, mood, at) {
    this.bubbles = this.bubbles.filter((b) => b.who !== p);
    this.bubbles.push({ who: p, mood, at });
  }
}
