// Decisions with no Cloudflare in them, so they can be tested with plain `node --test`.

/** How long the town has been awake this month. `since` is set while it is awake. */
export type Ledger = { month: string; awakeMs: number; since: number | null };

const monthOf = (ms: number) => new Date(ms).toISOString().slice(0, 7);

const monthStart = (ms: number) => {
  const date = new Date(ms);
  return Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), 1);
};

/** Awake time this month (UTC), counting the stretch the town is awake for now. */
export function awakeThisMonth(ledger: Ledger, now: number): number {
  const before = ledger.month === monthOf(now) ? ledger.awakeMs : 0;
  const current = ledger.since === null ? 0 : now - Math.max(ledger.since, monthStart(now));
  return before + Math.max(0, current);
}

export function started(ledger: Ledger, now: number): Ledger {
  if (ledger.since !== null) return ledger;
  return { month: monthOf(now), awakeMs: awakeThisMonth(ledger, now), since: now };
}

export function stopped(ledger: Ledger, now: number): Ledger {
  return { month: monthOf(now), awakeMs: awakeThisMonth(ledger, now), since: null };
}

export function timeLeft(ledger: Ledger, now: number, hoursPerMonth: number): number {
  return Math.max(0, hoursPerMonth * 3_600_000 - awakeThisMonth(ledger, now));
}

/** The first moment of next month (UTC), when the allowance starts again. */
export function nextMonth(now: number): number {
  const date = new Date(now);
  return Date.UTC(date.getUTCFullYear(), date.getUTCMonth() + 1, 1);
}

export type Asked = {
  method: string;
  path: string;
  accept: string;
  fetchSite: string | null;
  origin: string | null;
  host: string;
  awake: boolean;
};

export type Route = 'status' | 'wake' | 'forbidden' | 'not-allowed' | 'town' | 'asleep-page' | 'asleep-api';

/** Waking costs money, so only a page on this site may ask: a browser says where a request came from. */
function fromThisSite({ fetchSite, origin, host }: Asked): boolean {
  if (fetchSite) return fetchSite === 'same-origin';
  if (!origin) return false;
  try {
    return new URL(origin).host === host;
  } catch {
    return false;
  }
}

export function route(asked: Asked): Route {
  if (asked.path === '/_town/status') return 'status';
  if (asked.path === '/_town/wake') {
    if (asked.method !== 'POST') return 'not-allowed';
    return fromThisSite(asked) ? 'wake' : 'forbidden';
  }
  if (asked.awake) return 'town';
  // A sleeping town is never woken by an ordinary request: bots and forgotten tabs would keep it up.
  const page = (asked.method === 'GET' || asked.method === 'HEAD') && asked.accept.includes('text/html');
  return page ? 'asleep-page' : 'asleep-api';
}
