// A headless browser for the tools in this folder, driven through the Chrome
// DevTools Protocol. Nothing appears on screen. Set BROWSER to the path of Edge,
// Chrome or Chromium if it isn't found. Needs Node 22 or newer (for WebSocket).
import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export function findBrowser() {
  return [
    process.env.BROWSER,
    // Chrome first: headless Edge 159 on Windows stops drawing animation frames
    // for good about four seconds after a page loads, now and then (timers still
    // run). Its dots and walkers then freeze. Chrome doesn't. tools/flowcheck.mjs
    // found it.
    'C:/Program Files/Google/Chrome/Application/chrome.exe',
    'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
  ].find((p) => p && existsSync(p));
}

// open starts the browser with one page of the given size. It returns call(method,
// params) for the protocol, on(event, handler) for its events, and close().
export async function open({ width, height, scale = 1 }) {
  const browser = findBrowser();
  if (!browser) throw new Error('No browser found. Set BROWSER.');
  const profile = mkdtempSync(join(tmpdir(), 'undo-town-browser-'));
  const child = spawn(browser, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`, '--no-first-run', '--mute-audio', '--hide-scrollbars', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
  const close = async (call) => {
    if (call) await call('Browser.close').catch(() => {});
    child.kill();
    await sleep(300);
    try {
      rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
    } catch {
      // the browser may hold on to its folder for a moment; it is only a temp folder
    }
  };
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
    const handlers = new Map();
    const on = (method, handler) => handlers.set(method, handler);
    socket.onmessage = ({ data }) => {
      const m = JSON.parse(data);
      if (m.id) {
        const [ok, fail] = waiting.get(m.id);
        waiting.delete(m.id);
        m.error ? fail(new Error(m.error.message)) : ok(m.result);
      } else handlers.get(m.method)?.(m.params);
    };
    let sessionId;
    const call = (method, params = {}) => new Promise((ok, fail) => {
      waiting.set(++id, [ok, fail]);
      socket.send(JSON.stringify({ id, method, params, sessionId }));
    });
    on('Runtime.exceptionThrown', (p) => console.error('page error:', p.exceptionDetails.exception?.description ?? p.exceptionDetails.text));
    on('Runtime.consoleAPICalled', (p) => p.type !== 'debug' && console.log(`page ${p.type}:`, ...p.args.map((a) => a.value ?? a.description)));
    on('Log.entryAdded', (p) => console.error('page log:', p.entry.text, p.entry.url ?? ''));
    const { targetInfos } = await call('Target.getTargets');
    ({ sessionId } = await call('Target.attachToTarget', { targetId: targetInfos.find((t) => t.type === 'page').targetId, flatten: true }));
    await call('Runtime.enable');
    await call('Log.enable');
    await call('Page.enable');
    await call('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: scale, mobile: false });
    // evaluate runs an expression in the page and returns its value.
    const evaluate = async (expression) => {
      const r = await call('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
      if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text);
      return r.result.value;
    };
    return { call, on, evaluate, close: () => close(call) };
  } catch (err) {
    await close();
    throw err;
  }
}
