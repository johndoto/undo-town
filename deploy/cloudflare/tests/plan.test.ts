import test from 'node:test';
import assert from 'node:assert/strict';
import { awakeThisMonth, route, started, stopped, timeLeft, type Ledger } from '../src/plan.ts';

const HOUR = 3_600_000;
const at = (iso: string) => Date.parse(iso);
const empty: Ledger = { month: '', awakeMs: 0, since: null };

test('awake time adds up over a month', () => {
  let ledger = started(empty, at('2026-12-15T10:00:00Z'));
  ledger = stopped(ledger, at('2026-12-15T10:30:00Z'));
  ledger = started(ledger, at('2026-12-16T09:00:00Z'));
  assert.equal(awakeThisMonth(ledger, at('2026-12-16T09:15:00Z')), 0.75 * HOUR);
  ledger = stopped(ledger, at('2026-12-16T10:00:00Z'));
  assert.deepEqual(ledger, { month: '2026-12', awakeMs: 1.5 * HOUR, since: null });
});

test('a new month starts from nothing, even for a town awake at midnight', () => {
  const last = { month: '2026-11', awakeMs: 19 * HOUR, since: null };
  assert.equal(awakeThisMonth(last, at('2026-12-01T08:00:00Z')), 0);
  const overMidnight = started(last, at('2026-11-30T23:30:00Z'));
  assert.equal(awakeThisMonth(overMidnight, at('2026-12-01T00:20:00Z')), 20 * 60_000);
  assert.deepEqual(stopped(overMidnight, at('2026-12-01T00:20:00Z')), { month: '2026-12', awakeMs: 20 * 60_000, since: null });
});

test('starting twice keeps the first start', () => {
  const once = started(empty, at('2026-12-15T10:00:00Z'));
  assert.deepEqual(started(once, at('2026-12-15T10:10:00Z')), once);
});

test('time left counts down to nothing and never below', () => {
  const ledger = { month: '2026-12', awakeMs: 19.5 * HOUR, since: at('2026-12-20T10:00:00Z') };
  assert.equal(timeLeft(ledger, at('2026-12-20T10:00:00Z'), 20), 0.5 * HOUR);
  assert.equal(timeLeft(ledger, at('2026-12-20T11:00:00Z'), 20), 0);
});

const ask = (extra: Partial<Parameters<typeof route>[0]>) => route({
  method: 'GET', path: '/', accept: 'text/html', fetchSite: null, origin: null, host: 'undo-town.example', awake: false, ...extra,
});

test('a sleeping town shows the wake page to people and a short answer to scripts', () => {
  assert.equal(ask({}), 'asleep-page');
  assert.equal(ask({ path: '/architecture' }), 'asleep-page');
  assert.equal(ask({ path: '/api/state', accept: 'application/json' }), 'asleep-api');
  assert.equal(ask({ method: 'POST', path: '/api/undo/3', accept: '*/*' }), 'asleep-api');
});

test('an awake town gets everything except the keeper\'s own paths', () => {
  assert.equal(ask({ awake: true }), 'town');
  assert.equal(ask({ awake: true, method: 'POST', path: '/api/disasters/1' }), 'town');
  assert.equal(ask({ awake: true, path: '/_town/status' }), 'status');
});

test('only a click on this site can wake the town', () => {
  assert.equal(ask({ method: 'POST', path: '/_town/wake', fetchSite: 'same-origin' }), 'wake');
  assert.equal(ask({ method: 'POST', path: '/_town/wake', origin: 'https://undo-town.example' }), 'wake');
  assert.equal(ask({ method: 'POST', path: '/_town/wake', fetchSite: 'cross-site', origin: 'https://evil.example' }), 'forbidden');
  assert.equal(ask({ method: 'POST', path: '/_town/wake', origin: 'https://evil.example' }), 'forbidden');
  assert.equal(ask({ method: 'POST', path: '/_town/wake' }), 'forbidden');
  assert.equal(ask({ path: '/_town/wake' }), 'not-allowed');
});
