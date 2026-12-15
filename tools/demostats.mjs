// Measures the one-container demo (Dockerfile.demo): how long a cold start takes
// until GET /healthz says 200, and how much memory it uses idle and busy, under
// the limits of the machine it is meant for (--memory 1g --cpus 0.25).
//
//   node tools/demostats.mjs [--out bench/results] [--runs 3] [--idle 60] [--busy 60]
//                            [--port 8080] [--image undo-town-demo] [--no-build]
//                            [--machine "a Windows desktop PC"] [--public]
//
// --public starts the container as a website would, with -e PUBLIC_MODE=1
// -e BEHIND_PROXY=1, and saves demo-public.md and .json instead. Idle then waits
// until the townsfolk have dozed off (no page open), and in the busy part the
// disasters come from many visitor addresses (CF-Connecting-IP); a 429 from the
// rate limits is counted and waited out, not taken for a failure.
//
// It builds the image (unless --no-build), then starts a new container named
// undo-town-demostats once per run, so each start copies the baked town as a
// fresh machine would. The last one stays up for the idle and busy parts. Busy
// means live streams open, disasters and their Undo one after another, and the
// slider being dragged, all at once; it really presses the disasters, in that
// container only. Results go to <out>/demo.md and demo.json. The container is
// removed at the end. Needs Docker and Node 22 or newer.
import { execFile, execFileSync, spawn, spawnSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { summary, newestMistake, report, cgroup, cpuShare, visitor } from './demostats-lib.mjs';

const execFileAsync = promisify(execFile);

const args = process.argv.slice(2);
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const out = opt('out', 'bench/results');
const runs = Number(opt('runs', 3));
const idleFor = Number(opt('idle', 60));
const busyFor = Number(opt('busy', 60));
const port = opt('port', '8080');
const image = opt('image', 'undo-town-demo');
const machine = opt('machine', process.platform === 'win32' ? 'a Windows desktop PC' : `a ${process.platform} machine`);
const name = 'undo-town-demostats';
const isPublic = args.includes('--public');
const env = isPublic ? ['PUBLIC_MODE=1', 'BEHIND_PROXY=1'] : [];
const file = isPublic ? 'demo-public' : 'demo';
const limits = ['--memory', '1g', '--cpus', '0.25'];
const base = `http://127.0.0.1:${port}`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const docker = (...a) => execFileSync('docker', a, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }).trim();
const log = (...a) => console.log(new Date().toISOString().slice(11, 19), ...a);

function removeOurs() {
  try {
    docker('rm', '-f', name);
  } catch {}
}

async function answers() {
  try {
    const res = await fetch(`${base}/healthz`, { signal: AbortSignal.timeout(1000) });
    await res.text();
    return res.status;
  } catch {
    return 0;
  }
}

// coldStart starts a new container and times its /healthz from `docker start`.
async function coldStart() {
  removeOurs();
  docker('create', '--name', name, ...limits, ...env.flatMap((e) => ['-e', e]), '-p', `127.0.0.1:${port}:${port}`, image);
  const t0 = performance.now();
  const started = new Promise((resolve, reject) => {
    spawn('docker', ['start', name], { stdio: 'ignore' }).on('exit', (code) => (code ? reject(new Error(`docker start: ${code}`)) : resolve()));
  });
  let first503 = NaN;
  let live = NaN;
  while (performance.now() - t0 < 120_000) {
    const code = await answers();
    const t = performance.now() - t0;
    if (code === 503 && Number.isNaN(first503)) first503 = t;
    if (code === 200) {
      live = t;
      break;
    }
    if (code && code !== 503) throw new Error(`/healthz answered ${code} while starting`);
    await sleep(20);
  }
  await started;
  if (Number.isNaN(live)) throw new Error('the town never went live');
  if (Number.isNaN(first503)) log('note: /healthz never answered 503 before 200 this time (it was too quick to catch)');
  // What the supervisor itself says, from the moment it began. Its log goes to
  // the container's stderr.
  const logs = spawnSync('docker', ['logs', name], { encoding: 'utf8' });
  const m = /the town is live" after=([\d.]+)(ms|s)/.exec(logs.stdout + logs.stderr);
  const saidMs = m ? Number(m[1]) * (m[2] === 's' ? 1000 : 1) : NaN;
  return { first503: Math.round(first503), live: Math.round(live), said: saidMs };
}

// readCgroup asks the container's cgroup for its CPU time and memory. Async, so
// the busy part keeps going meanwhile.
async function readCgroup() {
  const script = 'cd /sys/fs/cgroup && cat cpu.stat && echo current $(cat memory.current) && echo peak $(cat memory.peak) && cat memory.stat';
  const { stdout } = await execFileAsync('docker', ['exec', name, 'sh', '-c', script], { encoding: 'utf8' });
  return { ...cgroup(stdout), at: performance.now() };
}

// sample reads the cgroup about every 2 s until `until`.
async function sample(until) {
  const mem = [];
  const cpu = [];
  let last = await readCgroup();
  while (Date.now() < until) {
    await sleep(2000);
    const now = await readCgroup();
    mem.push(now.memMiB);
    cpu.push(cpuShare(last, now));
    last = now;
  }
  return { mem: summary(mem), cpu: summary(cpu), peakMiB: last.peakMiB };
}

function processes() {
  const script = 'for d in /proc/[0-9]*; do r=$(grep VmRSS $d/status 2>/dev/null | tr -s " " | cut -d" " -f2); n=$(tr "\\0" " " < $d/cmdline 2>/dev/null); [ -n "$r" ] && echo "$r $n"; done';
  return docker('exec', name, 'sh', '-c', script)
    .split('\n')
    .map((l) => /^(\d+) (.*)$/.exec(l.trim()))
    .filter((m) => m && !/^(sh|grep|tr|cut) /.test(m[2]) && !m[2].includes('VmRSS'))
    .map((m) => ({ rss: Number(m[1]) / 1024, what: m[2].trim() }))
    .sort((a, b) => b.rss - a.rss);
}

async function getJSON(path) {
  const res = await fetch(base + path, { signal: AbortSignal.timeout(30_000) });
  if (!res.ok) throw new Error(`${path}: ${res.status}`);
  return res.json();
}

// post presses something as visitor `who`. In a public run a 429 is counted in
// n.turnedAway and waited out as Retry-After says, then it tries again.
async function post(path, who, n) {
  const headers = { Origin: base };
  if (isPublic) headers['CF-Connecting-IP'] = visitor(who);
  for (;;) {
    const res = await fetch(base + path, { method: 'POST', headers, signal: AbortSignal.timeout(90_000) });
    await res.text();
    if (res.status === 429 && isPublic) {
      n.turnedAway++;
      await sleep(1000 * (Number(res.headers.get('Retry-After')) || 1));
      continue;
    }
    if (!res.ok) throw new Error(`${path}: ${res.status}`);
    return;
  }
}

// untilAsleep waits until the townsfolk have dozed off by themselves, and says
// how long that took.
async function untilAsleep(limitMs) {
  const t0 = performance.now();
  while (performance.now() - t0 < limitMs) {
    if ((await getJSON('/api/townsfolk')).asleep) return performance.now() - t0;
    await sleep(1000);
  }
  throw new Error('the townsfolk never dozed off');
}

// busy keeps the town busy until `until`, the way visitors would.
async function busy(until, streams) {
  const n = { disasters: 0, undos: 0, rewinds: 0, errors: 0, streams, turnedAway: 0, visitors: 0 };
  const who = new Set();
  const stop = new AbortController();
  const open = Array.from({ length: streams }, async () => {
    try {
      const res = await fetch(`${base}/api/events`, { signal: stop.signal });
      for await (const _ of res.body); // read and forget, like a page that is open
    } catch {}
  });
  const disasters = (await getJSON('/api/disasters')).map((d) => d.id);
  let seen = (await getJSON('/api/history?limit=1'))[0]?.seq ?? 0;
  const firstTime = Date.now() - 10 * 60_000;
  const strikes = (async () => {
    for (let i = 0; Date.now() < until; i++) {
      try {
        who.add(visitor(i));
        await post(`/api/disasters/${disasters[i % disasters.length]}`, i, n);
        n.disasters++;
        let seq = 0;
        for (let tries = 0; !seq && tries < 50; tries++) {
          seq = newestMistake(await getJSON('/api/history?limit=30'), seen);
          if (!seq) await sleep(100);
        }
        if (!seq) throw new Error('the disaster never showed up in the history');
        seen = seq;
        await post(`/api/undo/${seq}`, i, n);
        n.undos++;
      } catch (err) {
        n.errors++;
        log('busy:', err.message);
        await sleep(500);
      }
    }
  })();
  const drags = Array.from({ length: 2 }, async () => {
    while (Date.now() < until) {
      const at = firstTime + Math.random() * (Date.now() - firstTime);
      try {
        await getJSON(`/api/state?at=${Math.round(at)}`);
        n.rewinds++;
      } catch (err) {
        n.errors++;
        log('busy:', err.message);
        await sleep(500);
      }
    }
  });
  const stats = await sample(until);
  await Promise.all([strikes, ...drags]);
  const procs = processes();
  stop.abort();
  await Promise.all(open);
  if (isPublic) n.visitors = who.size;
  else delete n.turnedAway, delete n.visitors;
  return { ...n, ...stats, procs };
}

try {
  if (await answers()) throw new Error(`something already answers on ${base}; pick another --port`);
  if (!args.includes('--no-build')) {
    log(`building ${image} from Dockerfile.demo`);
    execFileSync('docker', ['build', '-q', '-f', 'Dockerfile.demo', '-t', image, '.'], { stdio: 'inherit' });
  }
  if (port !== '8080') throw new Error('the image listens on 8080 unless PORT is set; this script starts it with nothing but the limits and -p, so use port 8080');
  const starts = [];
  for (let i = 1; i <= runs; i++) {
    const s = await coldStart();
    log(`cold start ${i}: 503 after ${s.first503} ms, live after ${s.live} ms (supervisor: ${s.said} ms)`);
    starts.push(s);
  }
  let asleepAfter;
  if (isPublic) {
    log('waiting for the townsfolk to doze off, with no page open');
    asleepAfter = await untilAsleep(180_000);
    log(`asleep after ${(asleepAfter / 1000).toFixed(0)} s`);
  }
  log(`idle for ${idleFor} s (10 s to settle first)`);
  await sleep(10_000);
  const idle = { seconds: idleFor, ...(await sample(Date.now() + idleFor * 1000)), asleepAfter };
  log(`idle memory: median ${idle.mem.median.toFixed(1)} MiB, highest ${idle.mem.max.toFixed(1)} MiB`);
  log(`busy for ${busyFor} s`);
  const b = await busy(Date.now() + busyFor * 1000, 5);
  log(`busy memory: median ${b.mem.median.toFixed(1)} MiB, highest ${b.mem.max.toFixed(1)} MiB; ${b.disasters} disasters, ${b.undos} undos, ${b.rewinds} rewinds, ${b.errors} errors`);
  const { procs, ...busyPart } = b;
  const result = {
    when: new Date().toISOString().slice(0, 16).replace('T', ' ') + ' UTC',
    machine: `Docker ${docker('version', '--format', '{{.Server.Version}} ({{.Server.Os}}/{{.Server.Arch}})')} on ${machine}`,
    image,
    imageMiB: Number(docker('image', 'inspect', '-f', '{{.Size}}', image)) / 1024 ** 2,
    limits: limits.join(' '),
    env,
    public: isPublic,
    starts,
    idle,
    busy: { seconds: busyFor, ...busyPart },
    processes: procs,
  };
  mkdirSync(out, { recursive: true });
  writeFileSync(join(out, `${file}.json`), JSON.stringify(result, null, 2) + '\n');
  writeFileSync(join(out, `${file}.md`), report(result));
  log(`saved ${join(out, `${file}.md`)} and ${file}.json`);
  if (b.errors) process.exitCode = 1;
} catch (err) {
  console.error(err.message);
  process.exitCode = 1;
} finally {
  removeOurs();
}
