// Takes pictures of the page with a headless browser. Nothing appears on screen.
//
//   node tools/shot.mjs out.png [--size 1366x650] [--wait 4000] [--scale 1]
//                       [--url http://127.0.0.1:8090] [--eval "js"] [--hover x,y]
//                       [--run "command"] [--series 5 --every 400]
//
// --eval runs in the page after it has loaded, and --run starts a shell command at
// that moment, such as a disaster in psql. --series takes several pictures, saved
// as out-1.png, out-2.png and so on. Set BROWSER to
// the path of Edge, Chrome or Chromium if it isn't found. Needs Node 22 or newer.
import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const args = process.argv.slice(2);
const out = args[0];
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const [width, height] = opt('size', '1366x650').split('x').map(Number);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const browser = [
  process.env.BROWSER,
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
  '/usr/bin/chromium',
  '/usr/bin/google-chrome',
].find((p) => p && existsSync(p));
if (!out || !browser) {
  console.error(out ? 'No browser found. Set BROWSER.' : 'Say where to save the picture.');
  process.exit(2);
}

const profile = mkdtempSync(join(tmpdir(), 'undo-town-shot-'));
const child = spawn(browser, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`, '--no-first-run', '--mute-audio', '--hide-scrollbars', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
try {
  const endpoint = await new Promise((found, failed) => {
    let text = '';
    child.stderr.on('data', (d) => {
      text += d;
      const m = text.match(/DevTools listening on (ws:\S+)/);
      if (m) found(m[1]);
    });
    child.on('exit', () => failed(new Error(`the browser stopped\n${text}`)));
  });
  const socket = new WebSocket(endpoint);
  await new Promise((r) => (socket.onopen = r));
  let id = 0;
  const waiting = new Map();
  socket.onmessage = ({ data }) => {
    const m = JSON.parse(data);
    if (m.id) {
      const [ok, fail] = waiting.get(m.id);
      m.error ? fail(new Error(m.error.message)) : ok(m.result);
    } else if (m.method === 'Runtime.exceptionThrown') console.error('page error:', m.params.exceptionDetails.exception?.description ?? m.params.exceptionDetails.text);
    else if (m.method === 'Runtime.consoleAPICalled' && m.params.type !== 'debug') console.log(`page ${m.params.type}:`, ...m.params.args.map((a) => a.value ?? a.description));
    else if (m.method === 'Log.entryAdded') console.error('page log:', m.params.entry.text, m.params.entry.url ?? '');
  };
  let sessionId;
  const call = (method, params = {}) => new Promise((ok, fail) => {
    waiting.set(++id, [ok, fail]);
    socket.send(JSON.stringify({ id, method, params, sessionId }));
  });
  const { targetInfos } = await call('Target.getTargets');
  ({ sessionId } = await call('Target.attachToTarget', { targetId: targetInfos.find((t) => t.type === 'page').targetId, flatten: true }));
  await call('Runtime.enable');
  await call('Log.enable');
  await call('Page.enable');
  await call('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: Number(opt('scale', 1)), mobile: false });
  await call('Page.navigate', { url: opt('url', 'http://127.0.0.1:8090') });
  await sleep(1500);
  if (opt('eval')) {
    const r = await call('Runtime.evaluate', { expression: opt('eval'), awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) console.error('eval failed:', r.exceptionDetails.exception?.description);
    else if (r.result.value !== undefined) console.log(r.result.value);
  }
  if (opt('hover')) {
    const [x, y] = opt('hover').split(',').map(Number);
    await call('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
  }
  if (opt('run')) spawn(opt('run'), { shell: true, stdio: ['ignore', 'inherit', 'inherit'], windowsHide: true });
  await sleep(Number(opt('wait', 3000)));
  const series = Number(opt('series', 1));
  for (let i = 1; i <= series; i++) {
    const { data } = await call('Page.captureScreenshot', { format: 'png' });
    writeFileSync(series > 1 ? out.replace(/\.png$/, `-${i}.png`) : out, Buffer.from(data, 'base64'));
    if (i < series) await sleep(Number(opt('every', 400)));
  }
  await call('Browser.close').catch(() => {});
} finally {
  child.kill();
  await sleep(300);
  try {
    rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
  } catch {
    // the browser may hold on to its folder for a moment; it is only a temp folder
  }
}
process.exit(0);
