// The parts of demostats.mjs that need no Docker, so they can be tested.

export function summary(values) {
  const v = values.filter((x) => Number.isFinite(x)).sort((a, b) => a - b);
  if (!v.length) return { n: 0, median: NaN, max: NaN, min: NaN };
  const mid = v.length >> 1;
  const median = v.length % 2 ? v[mid] : (v[mid - 1] + v[mid]) / 2;
  return { n: v.length, median, max: v[v.length - 1], min: v[0] };
}

// newestMistake finds, in /api/history's list (newest first), the newest record
// after `after` that somebody did and that Undo could take back: not the
// townsfolk, not an undo or a restore, not already undone, and not a change
// without a difference. 0 if there is none.
export function newestMistake(list, after) {
  for (const r of list) {
    if (r.seq <= after) return 0;
    if (r.kind !== 'change' || r.townsfolk || r.undoes || r.restores || r.undone || r.same) continue;
    return r.seq;
  }
  return 0;
}

const mib = (x) => (Number.isFinite(x) ? `${Math.round(x)} MiB` : 'n/a');
const pct = (x) => (Number.isFinite(x) ? `${x.toFixed(1)}%` : 'n/a');
const secs = (ms) => (Number.isFinite(ms) ? `${(ms / 1000).toFixed(2)} s` : 'n/a');

// visitor gives busy visitor number i an address of its own, sent as
// CF-Connecting-IP in a public run (with BEHIND_PROXY=1), so that each counts as
// somebody else, as on a real website. 203.0.113.0/24 is kept for documentation
// (RFC 5737), so it can't be anybody real.
export function visitor(i) {
  return `203.0.113.${(i % 250) + 1}`;
}

// report turns one run's figures into Markdown.
export function report(r) {
  const env = (r.env ?? []).map((e) => `-e ${e} `).join('');
  const idleWhat = r.public
    ? 'nobody watching, so the townsfolk are asleep'
    : 'the townsfolk at their usual pace, nobody watching';
  const live = summary(r.starts.map((s) => s.live));
  const first = summary(r.starts.map((s) => s.first503));
  const said = summary(r.starts.map((s) => s.said));
  const rows = [
    `# The town in one container: startup and memory`,
    '',
    `Measured by \`node tools/demostats.mjs\` on ${r.when}, on ${r.machine}.`,
    `Image \`${r.image}\` (${mib(r.imageMiB)} unpacked), started with \`docker run ${r.limits} ${env}-p ...\` and nothing else.`,
    '',
    '## Startup',
    '',
    `From \`docker start\` of a new container (so the baked town is copied, as on a fresh machine) until GET /healthz answers 200.`,
    `${r.starts.length} cold starts.`,
    '',
    '| | median | slowest | fastest |',
    '|---|---|---|---|',
    `| /healthz answers at all (503) | ${secs(first.median)} | ${secs(first.max)} | ${secs(first.min)} |`,
    `| /healthz answers 200, the town is live | ${secs(live.median)} | ${secs(live.max)} | ${secs(live.min)} |`,
    `| the same, as the supervisor's own log says it | ${secs(said.median)} | ${secs(said.max)} | ${secs(said.min)} |`,
    '',
    'The first two include Docker starting the container on this machine; the last one counts from the',
    'moment the supervisor itself began.',
    '',
    '## Memory',
    '',
    'Read from the container\'s cgroup about every 2 s. Memory is counted the way `docker stats` counts it: all the',
    'container\'s memory minus the file cache the kernel can drop at once. CPU is the share of one CPU used',
    'between two readings; the container may use 25%. "Peak" is the cgroup\'s own highest mark (memory.peak) since',
    'the container started, file cache included, so it is always the larger figure.',
    '',
    '| | samples | median | highest | peak | CPU median | CPU highest |',
    '|---|---|---|---|---|---|---|',
    `| Idle memory: ${idleWhat} (${r.idle.seconds} s) | ${r.idle.mem.n} | ${mib(r.idle.mem.median)} | ${mib(r.idle.mem.max)} | ${mib(r.idle.peakMiB)} | ${pct(r.idle.cpu.median)} | ${pct(r.idle.cpu.max)} |`,
    `| Busy memory: visitors at work (${r.busy.seconds} s) | ${r.busy.mem.n} | ${mib(r.busy.mem.median)} | ${mib(r.busy.mem.max)} | ${mib(r.busy.peakMiB)} | ${pct(r.busy.cpu.median)} | ${pct(r.busy.cpu.max)} |`,
    '',
    `"Busy" means ${r.busy.streams} live streams open (as ${r.busy.streams} open pages), a disaster and its Undo one after the other`,
    `without a pause (${r.busy.disasters} disasters and ${r.busy.undos} undos), and two visitors dragging the slider without a pause`,
    `(${r.busy.rewinds} past towns rebuilt), all at once. Requests that failed: ${r.busy.errors}.`,
  ];
  if (r.public) {
    const asleep = Number.isFinite(r.idle.asleepAfter) ? `${Math.round(r.idle.asleepAfter / 1000)} s` : 'a while';
    rows.push('',
      'Public mode was on, so its limits applied. Idle was measured once the townsfolk had dozed off,',
      `${asleep} after the container went live with no page open. In the busy part each disaster and its Undo`,
      `came from one of ${r.busy.visitors} visitor addresses in turn (sent as CF-Connecting-IP), as strangers on a website would.`,
      r.busy.turnedAway
        ? `The rate limits answered 429 ${r.busy.turnedAway} times; the script then waited as Retry-After said. Those aren't counted as failed.`
        : 'That stayed under the rate limits: no request got a 429.');
  }
  if (r.processes?.length) {
    rows.push('', 'Resident memory per process at the end of the busy part (`ps`, shared pages counted in each):', '',
      '| RSS | process |', '|---|---|', ...r.processes.map((p) => `| ${mib(p.rss)} | ${p.what} |`));
  }
  return rows.join('\n') + '\n';
}

// cgroup reads what the container's cgroup says: cpu.stat, then "current" and
// "peak" lines (memory.current and memory.peak), then memory.stat. memMiB is
// counted the way docker stats counts it: usage minus the inactive file cache,
// which the kernel can drop at once. peakMiB is the highest usage, cache included.
export function cgroup(text) {
  const v = {};
  for (const line of text.split('\n')) {
    const [k, n] = line.trim().split(/\s+/);
    if (k && n !== undefined && !(k in v)) v[k] = Number(n);
  }
  return {
    cpuUsec: v.usage_usec,
    memMiB: (v.current - (v.inactive_file ?? 0)) / 1024 ** 2,
    peakMiB: v.peak / 1024 ** 2,
  };
}

// cpuShare is the CPU used between two readings ({cpuUsec, at} with at in
// milliseconds), as a percentage of one CPU.
export function cpuShare(a, b) {
  return ((b.cpuUsec - a.cpuUsec) / 1000 / (b.at - a.at)) * 100;
}
