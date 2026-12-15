// node --test tools/demostats_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { summary, newestMistake, report, cgroup, cpuShare, visitor } from './demostats-lib.mjs';

test('a summary has the median, the highest and how many', () => {
  assert.deepEqual(summary([3, 1, 2]), { n: 3, median: 2, max: 3, min: 1 });
  assert.deepEqual(summary([4, 1, 3, 2]), { n: 4, median: 2.5, max: 4, min: 1 });
  assert.deepEqual(summary([]), { n: 0, median: NaN, max: NaN, min: NaN });
});

test('the newest mistake is what Undo should take back', () => {
  const list = [
    { seq: 9, kind: 'change', townsfolk: true },
    { seq: 8, kind: 'change', undoes: 7 }, // an undo, not a mistake
    { seq: 7, kind: 'change', undone: 'yes' },
    { seq: 6, kind: 'change', same: true },
    { seq: 5, kind: 'change' },
  ];
  assert.equal(newestMistake(list, 0), 5);
  assert.equal(newestMistake(list, 5), 0, 'nothing newer than 5');
  assert.equal(newestMistake([{ seq: 12, kind: 'change', restores: { seq: 3 } }, { seq: 11, kind: 'change' }], 0), 11);
});

test('the report names the machine and every figure', () => {
  const md = report({
    when: '2026-12-14T16:00:00Z', machine: 'Docker 29 on a Windows desktop PC', image: 'undo-town-demo', imageMiB: 300,
    limits: '--memory 1g --cpus 0.25',
    starts: [{ live: 1400, first503: 300, said: 1200 }, { live: 1500, first503: 310, said: 1300 }],
    idle: { seconds: 60, mem: summary([100, 110]), cpu: summary([1, 2]) },
    busy: { seconds: 60, mem: summary([150, 170]), cpu: summary([20, 25]), streams: 5, disasters: 10, undos: 10, rewinds: 300, errors: 0 },
    processes: [{ rss: 30, what: 'postgres' }],
  });
  for (const want of ['Windows desktop PC', '--cpus 0.25', 'Startup', 'Idle memory', 'Busy memory', '170', '1.45 s', '5 live streams']) {
    assert.ok(md.includes(want), `report lacks ${want}:\n${md}`);
  }
});

test('cgroup files give CPU time and memory the way docker stats counts it', () => {
  const text = [
    'usage_usec 249586', 'user_usec 100040', 'system_usec 149545', '',
    'current 130281472', 'peak 140000000',
    'anon 50000000', 'file 70000000', 'inactive_anon 0', 'inactive_file 60000000', 'active_file 10000000',
  ].join('\n');
  const c = cgroup(text);
  assert.equal(c.cpuUsec, 249586);
  assert.equal(c.peakMiB, 140000000 / 1024 ** 2);
  // docker stats: usage minus the file cache that could be dropped at once
  assert.equal(c.memMiB, (130281472 - 60000000) / 1024 ** 2);
  // CPU between two readings, as a share of one CPU
  assert.equal(cpuShare({ cpuUsec: 1_000_000, at: 0 }, { cpuUsec: 1_500_000, at: 2000 }), 25);
});

test('a public run says so, and how often the rate limits turned visitors away', () => {
  const md = report({
    when: '2026-12-14T16:00:00Z', machine: 'Docker 29 on a Windows desktop PC', image: 'undo-town-demo', imageMiB: 300,
    limits: '--memory 1g --cpus 0.25', env: ['PUBLIC_MODE=1', 'BEHIND_PROXY=1'], public: true,
    starts: [{ live: 1400, first503: 300, said: 1200 }],
    idle: { seconds: 60, mem: summary([50, 52]), cpu: summary([0.1, 0.2]) },
    busy: { seconds: 60, mem: summary([150, 170]), cpu: summary([20, 25]), streams: 5, disasters: 10, undos: 10, rewinds: 300, errors: 0, turnedAway: 7, visitors: 40 },
    processes: [],
  });
  for (const want of ['-e PUBLIC_MODE=1 -e BEHIND_PROXY=1', 'asleep', '429', '7', '40 visitor addresses']) {
    assert.ok(md.includes(want), `report lacks ${want}:\n${md}`);
  }
  assert.ok(!md.includes('at their usual pace'), 'in public mode nobody watching means the townsfolk doze');
});

test('each busy visitor has an address of its own, from the range kept for documentation', () => {
  assert.equal(visitor(0), '203.0.113.1');
  assert.equal(visitor(1), '203.0.113.2');
  assert.notEqual(visitor(0), visitor(249));
  assert.equal(visitor(250), visitor(0), 'it goes round after 250');
});

test('a public run that was never turned away says so plainly', () => {
  const md = report({
    when: 'x', machine: 'm', image: 'i', imageMiB: 1, limits: 'l', env: ['PUBLIC_MODE=1'], public: true,
    starts: [{ live: 1, first503: 1, said: 1 }],
    idle: { seconds: 1, mem: summary([1]), cpu: summary([1]), asleepAfter: 62_000 },
    busy: { seconds: 1, mem: summary([1]), cpu: summary([1]), streams: 5, disasters: 1, undos: 1, rewinds: 1, errors: 0, turnedAway: 0, visitors: 1 },
  });
  assert.ok(md.includes('no request got a 429'), md);
  assert.ok(md.includes('62 s after'), md);
});
