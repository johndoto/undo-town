// untilLive waits for a town to be live: it asks the given /healthz address
// every `every` ms until it answers 200, and returns how many ms that took.
// A town that has only just been started refuses the connection, resets it, or
// answers 503 for a few seconds; all of those just mean "not yet". It throws if
// the town isn't live within `within` ms, with the last answer it got.
//
// The checks in tools/ run straight after `docker run -d`, which returns long
// before the town is live, so each of them starts with this.
export async function untilLive(url, { within = 30_000, every = 250 } = {}) {
  const start = Date.now();
  let last = 'no answer yet';
  for (;;) {
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(2000) });
      await res.arrayBuffer();
      if (res.status === 200) return Date.now() - start;
      last = `${res.status}`;
    } catch (err) {
      last = err.cause?.code ?? err.name ?? String(err);
    }
    if (Date.now() - start >= within) throw new Error(`${url} wasn't live within ${Math.round(within / 1000)} s (last: ${last})`);
    await new Promise((r) => setTimeout(r, every));
  }
}
