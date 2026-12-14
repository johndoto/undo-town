// node --test tools/live_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { untilLive } from './live.mjs';

// listen starts a server on a free port and gives its /healthz address.
const listen = (handler) =>
  new Promise((resolve) => {
    const server = createServer(handler);
    server.listen(0, '127.0.0.1', () => resolve({ server, url: `http://127.0.0.1:${server.address().port}/undo-town/healthz` }));
  });

test('a town that is starting is waited for: reset connections, then 503, then 200', async () => {
  let asked = 0;
  const { server, url } = await listen((req, res) => {
    asked++;
    if (asked <= 2) return req.socket.destroy(); // not listening properly yet
    res.writeHead(asked <= 4 ? 503 : 200).end();
  });
  try {
    await untilLive(url, { within: 5000, every: 10 });
    assert.equal(asked, 5);
  } finally {
    server.close();
  }
});

test('a refused connection is waited for too', async () => {
  // Find a free port, then start listening on it only after a while.
  const { server: probe, url } = await listen(() => {});
  const port = probe.address().port;
  await new Promise((r) => probe.close(r));
  const late = createServer((req, res) => res.writeHead(200).end());
  setTimeout(() => late.listen(port, '127.0.0.1'), 300);
  try {
    const took = await untilLive(url, { within: 5000, every: 20 });
    assert.ok(took >= 250, `live after ${took} ms, before the server was there`);
  } finally {
    late.close();
  }
});

test('a town that never becomes live is an error that says what it answered', async () => {
  const { server, url } = await listen((req, res) => res.writeHead(503).end());
  try {
    await assert.rejects(untilLive(url, { within: 200, every: 20 }), /wasn't live within .*last: 503/);
  } finally {
    server.close();
  }
});
