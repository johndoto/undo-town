// Takes pictures of the page with a headless browser. Nothing appears on screen.
//
//   node tools/shot.mjs out.png [--size 1366x650] [--wait 4000] [--scale 1]
//                       [--url http://127.0.0.1:8090] [--eval "js"] [--hover x,y]
//                       [--run "command"] [--series 5 --every 400]
//
// --eval runs in the page after it has loaded, and --run starts a shell command at
// that moment, such as a disaster in psql. --series takes several pictures, saved
// as out-1.png, out-2.png and so on. Set BROWSER to the path of Edge, Chrome or
// Chromium if it isn't found. Needs Node 22 or newer.
import { spawn } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { open, sleep } from './browser.mjs';

const args = process.argv.slice(2);
const out = args[0];
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const [width, height] = opt('size', '1366x650').split('x').map(Number);
if (!out) {
  console.error('Say where to save the picture.');
  process.exit(2);
}

const page = await open({ width, height, scale: Number(opt('scale', 1)) });
try {
  await page.call('Page.navigate', { url: opt('url', 'http://127.0.0.1:8090') });
  await sleep(1500);
  if (opt('eval')) {
    try {
      const value = await page.evaluate(opt('eval'));
      if (value !== undefined) console.log(value);
    } catch (err) {
      console.error('eval failed:', err.message);
    }
  }
  if (opt('hover')) {
    const [x, y] = opt('hover').split(',').map(Number);
    await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
  }
  if (opt('run')) spawn(opt('run'), { shell: true, stdio: ['ignore', 'inherit', 'inherit'], windowsHide: true });
  await sleep(Number(opt('wait', 3000)));
  const series = Number(opt('series', 1));
  for (let i = 1; i <= series; i++) {
    const { data } = await page.call('Page.captureScreenshot', { format: 'png' });
    writeFileSync(series > 1 ? out.replace(/\.png$/, `-${i}.png`) : out, Buffer.from(data, 'base64'));
    if (i < series) await sleep(Number(opt('every', 400)));
  }
} finally {
  await page.close();
}
process.exit(0);
