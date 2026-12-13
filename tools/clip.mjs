// Records the clip at the top of the README: the town, the big red button, and
// one click on Undo. It drives a headless browser (nothing appears on screen),
// draws a pointer into the page so that the clicks can be seen, clicks for real,
// and turns what the browser painted into a GIF and an MP4 with ffmpeg.
//
//   node tools/clip.mjs docs/undo.gif [--mp4 docs/undo.mp4] [--url http://127.0.0.1:8090/?hour=12]
//                       [--size 1280x640] [--width 960] [--fps 15]
//
// It really deletes every building of the town it is pointed at, and then undoes
// that. Set FFMPEG to the path of ffmpeg if it isn't on the PATH, and BROWSER as for
// shot.mjs. Needs Node 22 or newer.
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { open, sleep } from './browser.mjs';

const args = process.argv.slice(2);
const out = args[0];
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const [width, height] = opt('size', '1280x640').split('x').map(Number);
const ffmpeg = process.env.FFMPEG || 'ffmpeg';
if (!out || !out.endsWith('.gif')) {
  console.error('Say where to save the GIF, such as docs/undo.gif.');
  process.exit(2);
}

// A pointer and a ring for clicks, drawn into the page. Only this tool adds them.
const pointer = `(() => {
  const p = document.createElement('div');
  p.id = 'clip-pointer';
  p.innerHTML = '<svg width="26" height="32" viewBox="0 0 13 16" shape-rendering="crispEdges"><path d="M1 1v12l3-3 2 5 2-1-2-5h4z" fill="#fff" stroke="#2a1f2d" stroke-width="1.2" stroke-linejoin="round"/></svg>';
  Object.assign(p.style, { position: 'fixed', left: '0', top: '0', zIndex: 99, pointerEvents: 'none', filter: 'drop-shadow(1px 2px 1px #0006)' });
  document.body.append(p);
  const style = document.createElement('style');
  style.textContent = '@keyframes clip-ring { from { transform: scale(.3); opacity: 1 } to { transform: scale(1.6); opacity: 0 } }' +
    '.clip-ring { position: fixed; z-index: 98; width: 44px; height: 44px; margin: -22px; border: 3px solid #ffd76a; border-radius: 50%; pointer-events: none; animation: clip-ring .5s ease-out forwards }';
  document.head.append(style);
  window.clipAt = [${width + 40}, ${Math.round(height * 0.55)}];
  p.style.transform = 'translate(' + clipAt[0] + 'px,' + clipAt[1] + 'px)';
  window.clipGlide = (x, y, ms) => new Promise((done) => {
    const [x0, y0] = clipAt;
    const start = performance.now();
    const step = (now) => {
      const t = Math.min(1, (now - start) / ms);
      const e = t < .5 ? 4 * t * t * t : 1 - (-2 * t + 2) ** 3 / 2;
      clipAt = [x0 + (x - x0) * e, y0 + (y - y0) * e];
      p.style.transform = 'translate(' + clipAt[0] + 'px,' + clipAt[1] + 'px)';
      t < 1 ? requestAnimationFrame(step) : done();
    };
    requestAnimationFrame(step);
  });
  window.clipRing = (x, y) => {
    const r = document.createElement('div');
    r.className = 'clip-ring';
    Object.assign(r.style, { left: x + 'px', top: y + 'px' });
    document.body.append(r);
    setTimeout(() => r.remove(), 600);
  };
})()`;

const frames = mkdtempSync(join(tmpdir(), 'undo-town-clip-'));
const page = await open({ width, height });
try {
  // The page allows no inline styles. The pointer below is the tool's, not the page's.
  await page.call('Page.setBypassCSP', { enabled: true });
  await page.call('Page.navigate', { url: opt('url', 'http://127.0.0.1:8090/?hour=12') });
  await sleep(3500); // the town fades in
  if (!(await page.evaluate('!!document.querySelector(".disaster.worst") && !document.body.classList.contains("in-past")'))) {
    throw new Error('the page has no red button: is the town running?');
  }
  await page.evaluate(pointer);

  // Every frame the browser paints, with its time.
  const shots = [];
  page.on('Page.screencastFrame', ({ data, metadata, sessionId }) => {
    const file = join(frames, `f${String(shots.length).padStart(5, '0')}.png`);
    writeFileSync(file, Buffer.from(data, 'base64'));
    shots.push({ file, at: metadata.timestamp });
    page.call('Page.screencastFrameAck', { sessionId }).catch(() => {});
  });
  await page.call('Page.startScreencast', { format: 'png', everyNthFrame: 1 });

  const middle = (selector) => page.evaluate(`(() => {
    const el = document.querySelector(${JSON.stringify(selector)});
    if (!el || el.offsetParent === null) return null;
    const r = el.getBoundingClientRect();
    return [Math.round(r.left + r.width * 0.45), Math.round(r.top + r.height * 0.6)];
  })()`);
  const press = async (selector, glide) => {
    let at = await middle(selector);
    for (let i = 0; !at && i < 30; i++) {
      await sleep(100);
      at = await middle(selector);
    }
    if (!at) throw new Error(`${selector} didn't show up`);
    await page.evaluate(`clipGlide(${at[0]}, ${at[1]}, ${glide})`);
    await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: at[0], y: at[1] });
    await sleep(350);
    await page.evaluate(`clipRing(${at[0]}, ${at[1]})`);
    await page.call('Input.dispatchMouseEvent', { type: 'mousePressed', x: at[0], y: at[1], button: 'left', clickCount: 1 });
    await sleep(90);
    await page.call('Input.dispatchMouseEvent', { type: 'mouseReleased', x: at[0], y: at[1], button: 'left', clickCount: 1 });
  };

  await sleep(2200); // a moment of everyday life
  await press('.disaster.worst', 1100); // DELETE FROM buildings;
  // After each click the pointer drifts off, as a hand would, so the button can be read.
  const drift = (dx, dy) => page.evaluate(`clipGlide(clipAt[0] + ${dx}, clipAt[1] + ${dy}, 700)`);
  await sleep(250);
  await drift(150, -90);
  await sleep(2600); // the town falls down, and the bar slides in
  await press('#oops .undo', 900);
  await sleep(250);
  await drift(110, 60);
  await sleep(4300); // the town builds itself up again
  await page.call('Page.stopScreencast');
  await sleep(200);
  if (shots.length < 20) throw new Error(`only ${shots.length} frames came`);

  // ffmpeg's concat list gives each frame the time until the next one.
  const list = shots.map((s, i) => `file '${s.file.replaceAll('\\', '/')}'\nduration ${((shots[i + 1]?.at ?? s.at + 0.5) - s.at).toFixed(4)}`);
  list.push(`file '${shots.at(-1).file.replaceAll('\\', '/')}'`);
  writeFileSync(join(frames, 'list.txt'), list.join('\n'));
  const run = (...a) => {
    const r = spawnSync(ffmpeg, ['-hide_banner', '-loglevel', 'error', '-y', '-f', 'concat', '-safe', '0', '-i', join(frames, 'list.txt'), ...a], { stdio: 'inherit', windowsHide: true });
    if (r.status !== 0) throw new Error(`ffmpeg failed${r.error ? `: ${r.error.message}` : ''}`);
  };
  const fps = Number(opt('fps', 15));
  const scaled = `scale=${Number(opt('width', 960))}:-2:flags=lanczos`;
  run('-vf', `fps=${fps},${scaled},split[a][b];[a]palettegen=max_colors=192:stats_mode=full[p];[b][p]paletteuse=dither=bayer:bayer_scale=5`, '-loop', '0', out);
  if (opt('mp4')) run('-vf', `fps=30,scale=${width}:-2:flags=lanczos,format=yuv420p`, '-c:v', 'libx264', '-crf', '20', '-preset', 'slow', '-movflags', '+faststart', '-an', opt('mp4'));
  console.log(`${shots.length} frames over ${(shots.at(-1).at - shots[0].at).toFixed(1)} s`);
} finally {
  await page.close();
  rmSync(frames, { recursive: true, force: true, maxRetries: 5 });
}
process.exit(0);
