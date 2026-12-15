// Checks the public demo's fresh starts and its sleepy townsfolk, in a headless
// browser (nothing appears on screen), on a demo container started with short
// times, for example:
//
//   docker run --rm -d --name undo-town-fresh -p 127.0.0.1:8099:8080 \
//     -e PUBLIC_MODE=1 -e RESET_EVERY=150s -e IDLE_PAUSE=15s -e STREAM_IDLE=15s undo-town-demo
//   node tools/freshcheck.mjs --container undo-town-fresh --url http://127.0.0.1:8099 --idle 15 --stream-idle 15 [--shots folder]
//
// With no page open, the townsfolk must doze off after the idle time (a pause
// marked asleep, in psql). Opening the town page must wake them, and the page
// must say when the town starts afresh. Then it presses the red button, so
// there are no buildings, and keeps using the page (the mouse moves now and
// then): when the time is up the page must load the fresh town by itself, with
// every building back, and say the next fresh start is a whole period away.
// Closed again, the townsfolk must doze off again.
//
// Then the forgotten tabs: a town page and an architecture page that nobody
// touches, and a town page in a hidden tab. Once all three doze, the townsfolk
// doze too, and at the next fresh start the pages must ask the demo for nothing
// at all (no timeline, no /api/fresh, no new town, no live stream), so the
// townsfolk of the fresh town doze off as if no page were open. A mouse move, or
// showing the tab, must then bring each page into the fresh town.
// It exits non-zero if anything is wrong. It takes about two periods.
import { execFileSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { open, sleep } from './browser.mjs';
import { untilLive } from './live.mjs';

const args = process.argv.slice(2);
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const base = opt('url', 'http://127.0.0.1:8099');
const container = opt('container', 'undo-town-fresh');
const idle = Number(opt('idle', '15')) * 1000;
const streamIdle = Number(opt('stream-idle', '15')) * 1000;
const shots = opt('shots', '');
if (shots) mkdirSync(shots, { recursive: true });

const problems = [];
const check = (ok, what) => {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}`);
  if (!ok) problems.push(what);
};
const psql = (sql) => execFileSync('docker', ['exec', container, 'psql', '-Atc', sql], { encoding: 'utf8' }).trim();
const dozing = () => psql('SELECT count(*) FROM townsfolk.pauses WHERE ended IS NULL AND asleep') === '1';
const buildings = () => Number(psql('SELECT count(*) FROM buildings'));
const fresh = async () => (await fetch(`${base}/api/fresh`)).json();
async function until(what, ok, ms) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(250)) if (await ok()) return true;
  check(false, what);
  return false;
}

await untilLive(`${base}/healthz`);
const baked = buildings();
const first = await fresh();
console.log(`town ${first.town}, ${baked} buildings, fresh again in ${Math.round(first.in / 1000)} s`);
if (first.in < 60_000) throw new Error('start this right after the container, or with a longer RESET_EVERY: the check needs a minute before the reset');

// 1. Nobody watching: they doze off.
if (await until('the townsfolk doze off with no page open', dozing, idle + 10_000)) check(true, 'the townsfolk dozed off with no page open');

// 2. Somebody opens the page: they wake, and the page says when the town starts afresh.
const page = await open({ width: 1366, height: 768 });
const shot = async (name) => {
  if (!shots) return;
  const { data } = await page.call('Page.captureScreenshot', { format: 'png' });
  writeFileSync(join(shots, name), Buffer.from(data, 'base64'));
};
await page.call('Page.navigate', { url: `${base}/?hour=12` });
const opened = Date.now();
if (await until('the townsfolk wake when a page opens', () => !dozing(), 5000)) check(true, `the townsfolk woke ${Date.now() - opened} ms after the page was opened`);
await until('the page says when the town starts afresh', () => page.evaluate(`!document.getElementById('fresh').hidden && /starts afresh in \\d+ minutes?/.test(document.getElementById('fresh').textContent)`), 5000);
check(await page.evaluate(`document.getElementById('hushed').hidden`), 'the page shows no pause sign');
console.log('     says:', await page.evaluate(`document.getElementById('fresh').textContent`));
await shot('fresh-1-open.png');

// 3. A disaster, then the fresh start with the page open and in use. A page
// nobody uses dozes after STREAM_IDLE, and then doesn't follow (see 5).
let x = 0;
const using = setInterval(() => {
  x = (x + 37) % 600;
  page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 300 + x, y: 700 }).catch(() => {});
}, 3000);
await page.evaluate(`window.beforeFresh = true; document.querySelector('.disaster.worst').click()`);
await until('the red button deleted the buildings', () => buildings() === 0, 5000);
check(buildings() === 0, 'the red button deleted every building');
await sleep(1500);
await shot('fresh-2-disaster.png');
const left = (await fresh()).in;
console.log(`     waiting ${Math.round(left / 1000)} s for the fresh start`);
await sleep(Math.max(0, left - 20_000));
await shot('fresh-3-soon.png');
const soon = await page.evaluate(`document.getElementById('fresh').textContent`);
check(/in \d+ seconds?\./.test(soon), `in the last minute it counts seconds: "${soon}"`);
// "Making a fresh town" may be up for only one /api/fresh round trip before the
// page reloads, far too short to catch by asking every 250 ms. So the page
// notes it itself, in sessionStorage, which outlives the reload.
await page.evaluate(`(() => {
  const note = () => {
    const said = (document.getElementById('status')?.textContent ?? '') + (document.getElementById('fresh')?.textContent ?? '');
    if (/fresh town/i.test(said)) sessionStorage.setItem('sawMaking', '1');
  };
  new MutationObserver(note).observe(document.body, { subtree: true, childList: true, characterData: true });
  note();
})()`);
const reloaded = await until('the page loads the fresh town by itself', async () => {
  const s = await page.evaluate(`JSON.stringify({ old: window.beforeFresh === true })`).then(JSON.parse).catch(() => null);
  return s && !s.old;
}, left + 30_000);
if (reloaded) {
  check(true, 'the page loaded the fresh town by itself');
  check((await page.evaluate(`sessionStorage.getItem('sawMaking')`)) === '1', 'meanwhile it said it was making a fresh town');
  await until('the fresh town is live on the page', () => page.evaluate(`document.getElementById('status').textContent === 'Recording'`), 10_000);
  await sleep(2000);
  await shot('fresh-4-after.png');
  const now = await fresh();
  check(now.town !== first.town, 'the front door has a new town');
  check(now.in > now.every - 60_000, `the next fresh start is a whole period away (${Math.round(now.in / 1000)} s)`);
  // The townsfolk are awake in the new town, and may have built or knocked down one already.
  const back = buildings();
  check(Math.abs(back - baked) <= 2, `the buildings are back (${back}, ${baked} in the baked town)`);
  const shown = await page.evaluate(`document.querySelectorAll('#feed li').length`);
  check(shown > 0, `the page lists the fresh town's history (${shown} entries)`);
}
clearInterval(using);
await page.close();

// 4. Nobody watching again: they doze off again.
const closed = Date.now();
if (await until('the townsfolk doze off again once the page is closed', dozing, idle + 15_000)) check(true, `the townsfolk dozed off again ${Math.round((Date.now() - closed) / 1000)} s after the page was closed`);

// 5. Forgotten tabs: they doze, and at the next fresh start they ask for nothing
// and wake nobody, until somebody is there.
const before = await fresh();
const needs = streamIdle + idle + 25_000;
if (before.in < needs) check(false, `enough time before the next fresh start for the forgotten tabs (${Math.round(before.in / 1000)} s, needs ${needs / 1000} s; use a longer RESET_EVERY or a shorter STREAM_IDLE)`);
else {
  // A tab that the browser says is hidden, until window.showTab().
  const HIDDEN = `(() => {
    let hidden = !sessionStorage.getItem('shown');
    Object.defineProperty(Document.prototype, 'hidden', { get: () => hidden, configurable: true });
    Object.defineProperty(Document.prototype, 'visibilityState', { get: () => (hidden ? 'hidden' : 'visible'), configurable: true });
    window.showTab = () => { sessionStorage.setItem('shown', '1'); hidden = false; document.dispatchEvent(new Event('visibilitychange')); };
  })()`;
  const tabs = [
    { name: 'the town page', path: '/?hour=12' },
    { name: 'the hidden town page', path: '/?hour=12', hidden: true },
    { name: 'the architecture page', path: '/architecture' },
  ];
  for (const t of tabs) {
    t.page = await open({ width: 1366, height: 768 });
    t.asked = [];
    await t.page.call('Network.enable');
    t.page.on('Network.requestWillBeSent', (e) => t.counting && t.asked.push(e.request.url.replace(base, '')));
    if (t.hidden) await t.page.call('Page.addScriptToEvaluateOnNewDocument', { source: HIDDEN });
    await t.page.call('Page.navigate', { url: base + t.path });
  }
  await sleep(3000);
  for (const t of tabs) await t.page.evaluate('window.beforeFresh = true');
  const state = (t) => t.page.evaluate(`JSON.stringify({ old: window.beforeFresh === true, status: document.getElementById('status').dataset.state, hidden: document.hidden, fresh: document.getElementById('fresh')?.textContent ?? '' })`).then(JSON.parse);
  check((await state(tabs[1])).hidden && !(await state(tabs[0])).hidden, 'one town page is in a hidden tab, the other is not');
  for (const t of tabs) {
    if (await until(`${t.name} dozes when nobody uses it`, async () => (await state(t)).status === 'dozing', streamIdle + 15_000)) check(true, `${t.name} dozes when nobody uses it`);
  }
  if (await until('the townsfolk doze with only dozing pages open', dozing, idle + 15_000)) check(true, 'the townsfolk dozed with only dozing pages open');
  for (const t of tabs) t.counting = true;
  const old = (await fresh()).town;
  console.log(`     waiting ${Math.round((await fresh()).in / 1000)} s for the next fresh start, touching nothing`);
  let next;
  await until('the next fresh start', async () => {
    next = await fresh().catch(() => null);
    return next && next.town !== old && next.ready;
  }, before.in + 60_000);
  const live = Date.now();
  // Nobody opened a stream in the fresh town, so its townsfolk doze off on time.
  if (await until('the townsfolk of the fresh town doze, as nobody is watching', dozing, idle + 15_000)) check(true, `the townsfolk of the fresh town dozed ${Math.round((Date.now() - live) / 1000)} s after it was live: no forgotten tab woke them`);
  await sleep(3000);
  for (const t of tabs) {
    const s = await state(t);
    check(s.old, `${t.name} stayed where it was (no reload into the fresh town)`);
    check(t.asked.length === 0, `${t.name} asked for nothing at the fresh start (${t.asked.length ? t.asked.slice(0, 5).join(', ') : 'no requests'})`);
  }
  const sign = (await state(tabs[0])).fresh;
  check(/Move the mouse/.test(sign), `the dozing town page says so: "${sign}"`);
  if (shots) writeFileSync(join(shots, 'fresh-5-forgotten.png'), Buffer.from((await tabs[0].page.call('Page.captureScreenshot', { format: 'png' })).data, 'base64'));
  check(dozing(), 'the townsfolk still doze');

  // Somebody is there: a mouse move, or the tab shown.
  const nudge = (t) => (t.hidden ? t.page.evaluate('window.showTab()') : t.page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 400, y: 300 }));
  for (const t of tabs) {
    await nudge(t);
    if (await until(`${t.name} loads the fresh town once somebody is there`, async () => !(await state(t).catch(() => ({ old: true }))).old, 10_000)) {
      check(true, `${t.name} loaded the fresh town once somebody was there (${t.hidden ? 'the tab was shown' : 'the mouse moved'})`);
    }
  }
  // A reloaded page counts as somebody who just came; it opens its stream.
  if (await until('the townsfolk wake for the pages', () => !dozing(), 10_000)) check(true, 'the townsfolk woke for the pages');
  if (shots) {
    await until('the town page is live again', async () => (await state(tabs[0])).status === 'recording', 10_000);
    await sleep(1500);
    writeFileSync(join(shots, 'fresh-6-back.png'), Buffer.from((await tabs[0].page.call('Page.captureScreenshot', { format: 'png' })).data, 'base64'));
  }
  for (const t of tabs) await t.page.close();
}

console.log(problems.length ? `\n${problems.length} problem(s)` : '\nall checks passed');
process.exit(problems.length ? 1 : 0);
