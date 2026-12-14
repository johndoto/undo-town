// Records the clip of the architecture page in the README: one change and one undo
// travelling the diagram. It drives a headless browser (nothing appears on screen)
// and turns what the browser painted into a GIF and an MP4 with ffmpeg.
//
//   node tools/flowclip.mjs docs/flow.gif [--mp4 docs/flow.mp4] [--url http://127.0.0.1:8090]
//                           [--size 1366x768] [--width 1000] [--fps 15]
//
// What it does, for real, on the town it is pointed at:
//   1. pauses the townsfolk, so the diagram is quiet and says it is waiting,
//   2. presses "Demolish one house", as the button on the town page does
//      (POST /api/disasters/demolish-one), and waits for that change to travel
//      from Postgres to the page,
//   3. presses Undo for it (POST /api/undo/<record>), and waits for the undo to go
//      to Postgres and its record to come back,
//   4. resumes the townsfolk, if it paused them.
// The requests are sent from inside the architecture page, so they are the same ones
// the town page sends. Set FFMPEG and BROWSER as for clip.mjs. Needs Node 22 or newer.
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { open, sleep } from './browser.mjs';
import { encode, screencast } from './encode.mjs';

const args = process.argv.slice(2);
const out = args[0];
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const [width, height] = opt('size', '1366x768').split('x').map(Number);
const base = opt('url', 'http://127.0.0.1:8090');
if (!out || !out.endsWith('.gif')) {
  console.error('Say where to save the GIF, such as docs/flow.gif.');
  process.exit(2);
}

const frames = mkdtempSync(join(tmpdir(), 'undo-town-flow-'));
const page = await open({ width, height });
const post = (path) => page.evaluate(`fetch(${JSON.stringify(path)}, { method: 'POST' }).then(async (r) => { if (!r.ok) throw new Error(await r.text()); return r.json(); })`);
const until = async (what, expression, tries = 120) => {
  for (let i = 0; i < tries; i++) {
    if (await page.evaluate(expression)) return;
    await sleep(250);
  }
  throw new Error(`gave up waiting for ${what}`);
};
const pageSays = (text) => `document.querySelector('[data-now="page"]').textContent.includes(${JSON.stringify(text)})`;
let paused = false;
try {
  await page.call('Page.navigate', { url: `${base}/architecture` });
  await sleep(3000);
  if (!(await page.evaluate('!!document.querySelector("#b-postgres")'))) throw new Error('no architecture page: is the town running?');
  const folk = await page.evaluate('fetch("/api/townsfolk").then((r) => r.json())');
  if (!folk.paused) {
    await post('/api/townsfolk/pause');
    paused = true;
  }
  await until('the diagram to go quiet', 'document.querySelector("#news").dataset.state === "waiting"');

  const shots = await screencast(page, frames);
  await sleep(2200); // waiting for changes

  await post('/api/disasters/demolish-one');
  const [record] = (await page.evaluate('fetch("/api/history?limit=10").then((r) => r.json())')).filter((r) => r.kind === 'change' && !r.townsfolk && !r.undoes && !r.restores);
  if (!record) throw new Error("the demolished house isn't in the history");
  console.log('change:', record.seq, record.text);
  await until('the change to reach the page', pageSays(record.text));
  await sleep(900);

  await post(`/api/undo/${record.seq}`);
  let back;
  for (let i = 0; !back && i < 40; i++) {
    await sleep(100);
    back = (await page.evaluate('fetch("/api/history?limit=10").then((r) => r.json())')).find((r) => r.undoes === record.seq);
  }
  if (!back) throw new Error("the undo's record didn't come");
  console.log('undo:', back.seq, back.text);
  await until('the undo to come back', pageSays(back.text));
  await sleep(1800);
  await page.call('Page.stopScreencast');
  await sleep(200);
  console.log(encode({ shots, folder: frames, gif: out, mp4: opt('mp4'), width, gifWidth: Number(opt('width', 1000)), fps: Number(opt('fps', 15)) }));
} finally {
  if (paused) await post('/api/townsfolk/resume').catch((err) => console.error("couldn't resume the townsfolk:", err.message));
  await page.close();
  rmSync(frames, { recursive: true, force: true, maxRetries: 5 });
}
process.exit(0);
