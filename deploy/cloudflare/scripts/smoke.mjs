// Checks a running Worker from the outside: the sleeping page, who may wake the town, and then the woken town.
//   node scripts/smoke.mjs [--base http://127.0.0.1:8788] [--asleep-only]
// --asleep-only stops before waking: a check of the live site that costs nothing, like
//   npm run smoke -- --base https://undo-town.johndoto.com --asleep-only
// --allow-challenge passes when Cloudflare's bot protection answers instead of the Worker. It challenges
// data-centre addresses such as GitHub's runners, so the check after a deploy can't always get through.
import { parseArgs } from 'node:util';
import assert from 'node:assert/strict';

const { values } = parseArgs({
  options: { base: { type: 'string', default: 'http://127.0.0.1:8788' }, 'asleep-only': { type: 'boolean' }, 'allow-challenge': { type: 'boolean' } },
});
const base = values.base.replace(/\/$/, '');
const html = { accept: 'text/html' };
const sameSite = { 'sec-fetch-site': 'same-origin' };
class Challenged extends Error {}

/** Cloudflare marks its bot-protection pages with this header; behind one, nothing here can be checked. */
async function ask(path, init) {
  const response = await fetch(base + path, { ...init, redirect: 'manual' });
  if (response.headers.get('cf-mitigated') === 'challenge') throw new Challenged(`Cloudflare's bot protection challenged ${path}`);
  return response;
}
const get = (path, headers = {}) => ask(path, { headers });
const post = (path, headers = {}) => ask(path, { method: 'POST', headers });

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function waitFor(what, check, seconds) {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; await sleep(1000)) {
    try {
      if (await check()) return;
    } catch (error) {
      if (error instanceof Challenged) throw error; // waiting won't get past it
      // not up yet
    }
  }
  throw new Error(`Gave up waiting for ${what} after ${seconds} s`);
}

async function step(name, run) {
  await run();
  console.log(`ok  ${name}`);
}

try {
  await waitFor('the Worker', async () => (await get('/_town/wake.css')).ok, 600);

  // Someone may be visiting a live site, so the sleeping checks are skipped there while it is awake.
  const awakeAlready = (await (await get('/_town/status')).json()).awake;
  if (awakeAlready && !values['asleep-only']) throw new Error('The town is already awake; this test needs a sleeping one.');
  const whileAsleep = (name, run) => (awakeAlready ? console.log(`--  ${name} (skipped: the town is awake)`) : step(name, run));

  await whileAsleep('a sleeping town shows the wake page', async () => {
    const response = await get('/', html);
    assert.equal(response.status, 200);
    assert.match(response.headers.get('content-security-policy') ?? '', /default-src 'self'/);
    assert.match(await response.text(), /Wake the town/);
  });

  await whileAsleep('scripts get a short answer instead of waking it', async () => {
    const response = await get('/api/state', { accept: 'application/json' });
    assert.equal(response.status, 503);
    assert.equal((await response.json()).asleep, true);
  });

  await step('only this site may wake it', async () => {
    assert.equal((await post('/_town/wake')).status, 403);
    assert.equal((await post('/_town/wake', { 'sec-fetch-site': 'cross-site', origin: 'https://example.com' })).status, 403);
    assert.equal((await get('/_town/wake')).status, 405);
  });

  await step('the status says whether it is awake and what time is left', async () => {
    const status = await (await get('/_town/status')).json();
    assert.equal(status.awake, awakeAlready);
    assert.equal(typeof status.minutesLeft, "number");
  });

  await step('the wake page has its files', async () => {
    for (const file of ['wake.js', 'wake.css', 'undo.mp4', 'oops.png', 'icon.svg']) assert.equal((await get(`/_town/${file}`)).status, 200, file);
  });

  if (!values['asleep-only']) {
    await step('a click wakes it', async () => {
      const response = await post('/_town/wake', sameSite);
      assert.equal(response.status, 200, await response.clone().text());
    });

    await step('the town comes up', () => waitFor('/healthz to say 200', async () => (await get('/healthz')).status === 200, 120));

    await step('the town page is served, in public mode', async () => {
      const page = await (await get('/', html)).text();
      assert.doesNotMatch(page, /Wake the town/);
      assert.match(page, /Undo Town/);
      assert.equal((await get('/metrics')).status, 404);
      assert.equal((await (await get('/_town/status')).json()).awake, true);
    });

    await step('a disaster goes through the Worker', async () => {
      const disasters = await (await get('/api/disasters', { accept: 'application/json' })).json();
      assert.ok(Array.isArray(disasters) && disasters.length > 0);
      const response = await post(`/api/disasters/${disasters[0].id}`, sameSite);
      assert.ok(response.status < 300, `${response.status} ${await response.text()}`);
    });
  }

  console.log('All good.');
} catch (error) {
  if (!(error instanceof Challenged)) throw error;
  console.log(`${error.message}, so the site couldn't be checked from here.`);
  process.exitCode = values['allow-challenge'] ? 0 : 1;
}
