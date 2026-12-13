// Takes the pictures in the README from a running town, with a headless browser
// (nothing appears on screen):
//
//   oops.png    just after the big red button, with the undo bar
//   rewind.png  the slider dragged back to that moment
//   story.png   a house's story, after the red button tore it down and Undo put it back
//   paused.png  the townsfolk paused, with the sign and the stripes on the slider
//   night.png   the town at night
//
//   node tools/pictures.mjs docs [--url http://127.0.0.1:8090]
//
// Like clip.mjs it really presses the red button, Undo and Pause, so point it at a
// town of your own that has been running for a minute or so. It resumes the
// townsfolk at the end. Set BROWSER as for shot.mjs. Needs Node 22 or newer.
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { open, sleep } from './browser.mjs';

const args = process.argv.slice(2);
const folder = args[0];
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const base = opt('url', 'http://127.0.0.1:8090');
if (!folder) {
  console.error('Say which folder the pictures go in, such as docs.');
  process.exit(2);
}

const page = await open({ width: 1366, height: 650 });
const size = (width, height) => page.call('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false });
const go = async (path, wait = 4000) => {
  await page.call('Page.navigate', { url: base + path });
  await sleep(wait); // the town fades in
};
const shoot = async (name) => {
  const { data } = await page.call('Page.captureScreenshot', { format: 'png' });
  writeFileSync(join(folder, name), Buffer.from(data, 'base64'));
  console.log('saved', name);
};
const clickAt = async (x, y) => {
  await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
  await page.call('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 });
  await page.call('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 });
};
// click presses a visible element in its middle, as a visitor would.
const click = async (selector) => {
  for (let i = 0; i < 50; i++) {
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
const until = async (what, expression, tries = 60) => {
  for (let i = 0; i < tries; i++) {
    if (await page.evaluate(expression)) return;
    await sleep(250);
  }
  throw new Error(`gave up waiting for ${what}`);
};

try {
  await go('/?hour=12');
  if (await page.evaluate('document.querySelector("#hush")?.getAttribute("aria-pressed") === "true"')) {
    throw new Error('the townsfolk are paused: resume them first, so the town looks alive');
  }

  // The red button, and the bar a moment later.
  await click('.disaster.worst');
  await until('the undo bar', '!document.querySelector("#oops").hidden && !!document.querySelector("#oops .undo")');
  await sleep(2200); // the houses have sunk
  await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 1360, y: 5 });
  await shoot('oops.png');
  await click('#oops .undo');
  await until('the undo', '/Put back/.test(document.querySelector("#oops").textContent)');
  await sleep(6000); // the town builds itself up again, and life goes on a little

  // The slider, one change at a time, back to the red button.
  await size(1280, 640);
  await go('/?hour=12');
  await page.evaluate('document.querySelector("#timeline").focus()');
  for (let i = 0; ; i++) {
    if (i > 200) throw new Error("the red button wasn't found on the slider");
    await page.call('Input.dispatchKeyEvent', { type: 'keyDown', key: 'ArrowLeft', code: 'ArrowLeft', windowsVirtualKeyCode: 37 });
    await page.call('Input.dispatchKeyEvent', { type: 'keyUp', key: 'ArrowLeft', code: 'ArrowLeft', windowsVirtualKeyCode: 37 });
    await sleep(300);
    if (await page.evaluate('/^Deleted \\d+ buildings/.test(document.querySelector("#past-what").textContent.replace(/^.*?: /, ""))')) break;
  }
  await sleep(2500); // the light and the film settle
  await shoot('rewind.png');

  // A house's story: one the red button tore down, with the most changes.
  await size(1366, 650);
  await go('/?hour=12');
  const house = await page.evaluate(`(async () => {
    const state = await (await fetch('/api/state')).json();
    let best = null;
    for (const b of state.tables.buildings.rows) {
      if (!['house', 'cottage', 'townhouse'].includes(b.kind)) continue;
      const story = await (await fetch('/api/row?table=buildings&key=' + b.id)).json();
      const n = story.changes.filter((c) => c.kind === 'change').length;
      if (!best || n > best.n) best = { n, x: Number(b.x), y: Number(b.y) };
    }
    const town = document.querySelector('#town').getBoundingClientRect();
    const across = town.width / document.querySelector('#town').width;
    return best && [Math.round(town.left + (best.x * 16 + 10) * across), Math.round(town.top + (best.y * 16 + 9) * across)];
  })()`);
  if (!house) throw new Error('no house in town');
  await clickAt(...house);
  await until('the story', '!document.querySelector("#story").hidden');
  await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 1360, y: 5 });
  await sleep(1500);
  await shoot('story.png');

  // The townsfolk paused, with the pointer on the paused stretch of the slider.
  await go('/?hour=12');
  await click('#hush');
  await until('the pause', 'document.querySelector("#hush").getAttribute("aria-pressed") === "true"');
  await sleep(25000);
  const stretch = await page.evaluate(`(() => {
    const r = document.querySelector('#timeline').getBoundingClientRect();
    return [Math.round(r.right - 14), Math.round(r.top + r.height / 2)];
  })()`);
  await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: stretch[0], y: stretch[1] });
  await sleep(600);
  await shoot('paused.png');
  await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 1360, y: 5 });
  await click('#hush');
  await until('the townsfolk to go on', 'document.querySelector("#hush").getAttribute("aria-pressed") === "false"');

  // The town at night.
  await go('/?hour=23', 5000);
  await shoot('night.png');
} finally {
  await page.close();
}
process.exit(0);
