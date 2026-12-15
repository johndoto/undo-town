// Checks a running town under its base path in a headless browser (nothing
// appears on screen). Give it the address of the town page, base path and all:
//
//   docker run --rm -d --name undo-town-base -p 127.0.0.1:8099:8080 -e BASE_PATH=/undo-town/ undo-town-demo
//   node tools/basecheck.mjs --url http://127.0.0.1:8099/undo-town/ [--shots folder]
//
// and with BASE_PATH unset, --url http://127.0.0.1:8099/ checks the same at the root.
// A town that never starts afresh has no /api/fresh, so its 404 is expected there.
//
// It waits up to 30 s for /healthz under the base to answer 200, so it can run
// straight after `docker run -d`, then opens the town page, presses the red
// button and Undo, steps the slider back to the red button and returns to Live,
// follows "How it works" to the architecture page and "Back to the town" home
// again. All the while it watches every request the browser makes: each must
// stay under the base path and be answered without an error, and the live
// stream must open on both pages. It exits non-zero if anything is wrong.
//
// It really presses the red button and Undo, so point it at a town of your own.
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { open, sleep } from './browser.mjs';
import { untilLive } from './live.mjs';

const args = process.argv.slice(2);
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const town = new URL(opt('url', 'http://127.0.0.1:8099/undo-town/'));
if (!town.pathname.endsWith('/')) town.pathname += '/';
const base = town.pathname;
const shots = opt('shots', '');
if (shots) mkdirSync(shots, { recursive: true });

const problems = [];
const expect = (ok, what) => {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}`);
  if (!ok) problems.push(what);
};

// Before the browser: /healthz under the base, and, if there is a base, the
// root left alone and the base without its slash sent on to the base. A town
// started a moment ago refuses or answers 503 for a while, so wait for it.
try {
  const took = await untilLive(new URL('healthz', town));
  expect(true, `${base}healthz answers 200 (live after ${(took / 1000).toFixed(1)} s)`);
} catch (err) {
  expect(false, err.message);
  console.log(`\n${problems.length} problem(s)`);
  process.exit(1);
}
if (base !== '/') {
  const root = await fetch(new URL('/api/history', town));
  expect(root.status === 404, `/api/history outside the base is ${root.status}, not served`);
  const bare = await fetch(new URL(base.slice(0, -1), town), { redirect: 'manual' });
  expect(bare.status === 308 && new URL(bare.headers.get('location'), new URL(base.slice(0, -1), town)).pathname === base, `${base.slice(0, -1)} leads to ${base} (${bare.status} ${bare.headers.get('location')})`);
}

const page = await open({ width: 1366, height: 650 });
const requests = new Map(); // requestId -> { url, type, status }
page.on('Network.requestWillBeSent', (p) => requests.set(p.requestId, { url: p.request.url, type: p.type, status: 0 }));
page.on('Network.responseReceived', (p) => {
  const r = requests.get(p.requestId);
  if (r) r.status = p.response.status;
});
page.on('Network.loadingFailed', (p) => {
  const r = requests.get(p.requestId);
  if (r && !p.canceled) r.failed = p.errorText;
});
await page.call('Network.enable');

const shoot = async (name) => {
  if (!shots) return;
  const { data } = await page.call('Page.captureScreenshot', { format: 'png' });
  writeFileSync(join(shots, name), Buffer.from(data, 'base64'));
};
const clickAt = async (x, y) => {
  await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
  await page.call('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 });
  await page.call('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 });
};
// click presses a visible element in its middle, as a visitor would.
const click = async (selector) => {
  for (let i = 0; i < 80; i++) {
    const at = await page.evaluate(`(() => {
      const el = document.querySelector(${JSON.stringify(selector)});
      if (!el || el.offsetParent === null || el.disabled) return null;
      const r = el.getBoundingClientRect();
      return [Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2)];
    })()`);
    if (at) return clickAt(...at);
    await sleep(100);
  }
  throw new Error(`${selector} didn't show up`);
};
const until = async (what, expression, tries = 80) => {
  for (let i = 0; i < tries; i++) {
    if (await page.evaluate(expression)) return true;
    await sleep(250);
  }
  expect(false, `gave up waiting for ${what}`);
  return false;
};
const where = () => page.evaluate('location.pathname');
const key = async (name, code) => {
  await page.call('Input.dispatchKeyEvent', { type: 'keyDown', key: name, code: name, windowsVirtualKeyCode: code });
  await page.call('Input.dispatchKeyEvent', { type: 'keyUp', key: name, code: name, windowsVirtualKeyCode: code });
};

try {
  // The town page.
  await page.call('Page.navigate', { url: new URL('?hour=12', town).href });
  await until('the disasters', '!!document.querySelector(".disaster.worst")');
  await sleep(3000);
  expect(await where() === base, `the town page is at ${await where()}`);
  expect(await page.evaluate('document.querySelector("#town").width > 0'), 'the town is drawn');

  // The red button, the bar, Undo.
  await click('.disaster.worst');
  if (await until('the undo bar', '!document.querySelector("#oops").hidden && !!document.querySelector("#oops .undo")')) {
    const said = await page.evaluate('document.querySelector("#oops").textContent');
    expect(/Deleted \d+ buildings/.test(said), `the bar says what happened: ${said.trim().slice(0, 60)}`);
    await sleep(1500);
    await shoot('oops.png');
    await click('#oops .undo');
    if (await until('the undo', '/Put back/.test(document.querySelector("#oops").textContent)')) {
      expect(true, `Undo: ${(await page.evaluate('document.querySelector("#oops").textContent')).trim().slice(0, 70)}`);
    }
    await sleep(3000);
  }

  // The slider, one change at a time, back to the red button, then Live.
  await page.evaluate('document.querySelector("#timeline").focus()');
  let found = false;
  for (let i = 0; i < 200 && !found; i++) {
    await key('ArrowLeft', 37);
    await sleep(250);
    found = await page.evaluate('/Deleted \\d+ buildings/.test(document.querySelector("#past-what").textContent)');
  }
  expect(found, 'the slider rewinds to the red button');
  await sleep(1500);
  const rewound = await page.evaluate('document.querySelector("#past-when").textContent');
  expect(!!rewound, `viewing the past at ${rewound}`);
  await shoot('rewind.png');
  await click('#live');
  await until('Live', 'document.querySelector("#past").inert');

  // How it works, and back.
  await click('.how-link');
  await sleep(500);
  await until('the architecture page', `location.pathname === ${JSON.stringify(base + 'architecture')}`);
  await until('the diagram recording', 'document.getElementById("status")?.dataset.state === "recording"');
  expect(await where() === base + 'architecture', `"How it works" opens ${await where()}`);
  await sleep(4000);
  await shoot('architecture.png');
  await click('.to-town');
  await sleep(500);
  await until('the town again', `location.pathname === ${JSON.stringify(base)} && !!document.querySelector(".disaster.worst")`);
  expect(await where() === base, `"Back to the town" opens ${await where()}`);
  await sleep(1000);
} catch (err) {
  expect(false, err.message);
} finally {
  await page.close();
}

// Every request the browser made.
const ours = [...requests.values()].filter((r) => r.url.startsWith(town.origin));
const outside = ours.filter((r) => !new URL(r.url).pathname.startsWith(base));
// A town that never starts afresh (no PUBLIC_MODE, no RESET_EVERY) has no
// /api/fresh: the page then shows no reset line, as meant.
const fresh = await fetch(new URL('api/fresh', town));
const noResets = fresh.status === 404;
const bad = ours.filter((r) => r.failed || (r.status >= 400 && !(noResets && r.status === 404 && new URL(r.url).pathname === base + 'api/fresh')));
if (!noResets) expect(fresh.status === 200, `${base}api/fresh answers ${fresh.status}`);
const kinds = (t) => ours.filter((r) => r.type === t).length;
expect(ours.length > 20, `${ours.length} requests: ${kinds('Document')} pages, ${kinds('Script')} scripts, ${kinds('Stylesheet')} stylesheets, ${kinds('Fetch')} API calls, ${kinds('EventSource')} live streams`);
expect(outside.length === 0, `every request stays under ${base}${outside.length ? `: ${outside.map((r) => r.url).join(', ')}` : ''}`);
expect(bad.length === 0, `every request was answered${bad.length ? `: ${bad.map((r) => `${r.url} ${r.status || r.failed}`).join(', ')}` : ''}`);
const streams = ours.filter((r) => r.type === 'EventSource' && new URL(r.url).pathname === base + 'api/events');
expect(streams.length >= 3 && streams.every((r) => r.status === 200 || (!r.status && !r.failed)), `live streams opened on both pages (${streams.length}, ${streams.map((r) => r.status).join(' ')})`);
const posts = [...requests.values()].filter((r) => /api\/(disasters|undo)\//.test(r.url));
expect(posts.length >= 2, `the red button and Undo were asked for under the base (${posts.map((r) => new URL(r.url).pathname).join(', ')})`);

console.log(problems.length ? `\n${problems.length} problem(s)` : '\nall good');
process.exit(problems.length ? 1 : 0);
