// The page's own copy of the tables, kept up to date by the live stream.

import { away, dozeOff, whenSomebodyIsThere } from './awake.js';

// keyOf says what identifies a row. Roads have no id, only a place.
export const keyOf = (table, row) => (table === 'roads' ? `${row.x},${row.y}` : row.id);

// rowQuery names a row in a request.
export function rowQuery(table, row) {
  const key = table === 'roads' ? [row.x, row.y] : [row.id];
  return new URLSearchParams([['table', table], ...key.map((k) => ['key', k])]).toString();
}

// touches tells whether a record may have changed a row.
export function touches(record, table, row) {
  const key = keyOf(table, row);
  return (record.changes ?? []).some((c) => c.table === table && (c.op === 'truncate' || (c.old && keyOf(table, c.old) === key) || (c.new && keyOf(table, c.new) === key)));
}

export const columnsThatDiffer = (a, b) => Object.keys(a).filter((col) => a[col] !== b[col]);

// rowsThatDiffer counts the rows that putting a table back would change.
export function rowsThatDiffer(then = new Map(), now = new Map()) {
  let n = 0;
  for (const [key, row] of then) {
    const other = now.get(key);
    if (!other || columnsThatDiffer(row, other).length) n += 1;
  }
  for (const key of now.keys()) if (!then.has(key)) n += 1;
  return n;
}

// tablesOf turns an answer of /api/state into { name: Map(key -> row) }.
export const tablesOf = (state) => Object.fromEntries(Object.entries(state.tables).map(([name, t]) => [name, new Map(t.rows.map((r) => [keyOf(name, r), r]))]));

// applyRecord carries out one record on a set of tables ({ name: Map }) and calls
// put(table, row) and drop(table, row) for everything that changed.
export function applyRecord(tables, record, put, drop) {
  for (const { table, op, old, new: now } of record.changes ?? []) {
    const rows = (tables[table] ??= new Map());
    if (op === 'truncate') {
      for (const row of rows.values()) drop(table, row);
      rows.clear();
      continue;
    }
    const from = old && keyOf(table, old);
    const to = now && keyOf(table, now);
    if (old && from !== to) {
      rows.delete(from);
      drop(table, old);
    }
    if (now) {
      rows.set(to, now);
      put(table, now);
    }
  }
}

// connect loads the tables and then follows the stream. The stream continues from
// the exact record the tables were loaded at, so nothing is missed or done twice.
//
// on = { load(tables, seq), record(record), stats(stats), lost() }
export function connect(on) {
  let seq = 0;
  let queue = Promise.resolve(); // one thing at a time, in order
  const next = (work) => (queue = queue.then(work).catch((err) => console.error(err)));

  async function load() {
    for (;;) {
      try {
        const res = await fetch('/api/state');
        if (!res.ok) throw new Error(res.statusText);
        const state = await res.json();
        seq = state.seq;
        await on.load(tablesOf(state), seq);
        return;
      } catch (err) {
        console.warn('loading the town failed, trying again', err);
        on.lost();
        await new Promise((done) => setTimeout(done, 1500));
      }
    }
  }

  function listen() {
    const stream = new EventSource(`/api/events?after=${seq}`);
    stream.addEventListener('record', (e) =>
      next(() => {
        const record = JSON.parse(e.data);
        if (record.seq <= seq) return;
        seq = record.seq;
        on.record(record);
      }),
    );
    stream.addEventListener('reload', () => next(load));
    stream.addEventListener('stats', (e) => next(() => on.stats(JSON.parse(e.data))));
    // Public mode: the stream ended after a while (see awake.js). The next one
    // picks up after the last record we have, so nothing is missed.
    stream.addEventListener('bye', (e) => {
      stream.close();
      on.dozing?.();
      dozeOff(listen, Number(e.data) || 0);
    });
    stream.addEventListener('error', () => {
      on.lost();
      // Nobody is there (a hidden tab, say, while the town starts afresh): try
      // again once somebody is, rather than every few seconds for nobody.
      if (away()) {
        stream.close();
        whenSomebodyIsThere(listen, 0);
        return;
      }
      // The browser reconnects by itself, unless it has given up.
      if (stream.readyState === EventSource.CLOSED) setTimeout(listen, 2000);
    });
  }

  next(load).then(listen);
}
