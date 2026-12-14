// Checks that the architecture page fits common windows, with a headless browser.
// Nothing appears on screen. Needs the page running.
//
//   node tools/fitcheck.mjs [--url http://127.0.0.1:8090] [--sizes 1366x650,1280x600]
//
// In each window size: the legend and the news must be in view without scrolling,
// both lines of news must be readable (not cut off with "..."), the diagram must be
// whole from side to side, and there must be nothing to scroll sideways to. A window
// under about 760 px wide, or too short for the diagram even at HEIGHT_FLOOR in
// static/flow.js, is allowed to scroll, so only the news is checked there. In every size
// the diagram must also stay the same height when the signs' live lines get longer.
// Prints one line per size and exits with 1 if any check failed.
import { HEIGHT_FLOOR } from '../internal/web/static/flow.js';
import { open, sleep } from './browser.mjs';

const args = process.argv.slice(2);
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const url = `${opt('url', 'http://127.0.0.1:8090')}/architecture`;
const sizes = opt('sizes', '1920x1080,1366x768,1366x650,1280x600,1100x650,1000x650,800x700,600x900').split(',');

let failed = 0;
for (const size of sizes) {
  const [width, height] = size.split('x').map(Number);
  const page = await open({ width, height, scale: 1 });
  try {
    await page.call('Page.navigate', { url });
    await sleep(2500); // long enough for the "Waiting for changes" words, the longest usual news
    const got = JSON.parse(await page.evaluate(`JSON.stringify((() => {
      const view = { w: document.documentElement.clientWidth, h: document.documentElement.clientHeight };
      const box = (sel) => document.querySelector(sel).getBoundingClientRect();
      const cut = (el) => el.scrollHeight > el.clientHeight + 1 || el.scrollWidth > el.clientWidth + 1;
      const scroller = document.querySelector('.diagram-scroll');
      const d = box('#diagram');
      return {
        view,
        bottom: Math.round(Math.max(box('.legend').bottom, box('#news').bottom)),
        diagram: [Math.round(d.left), Math.round(d.right), Math.round(d.bottom)],
        scale: document.getElementById('diagram').style.transform.match(/scale\\(([\\d.]+)/)?.[1] ?? '1',
        cut: [...document.querySelectorAll('#news p')].filter(cut).map((p) => p.id),
        sideways: (getComputedStyle(scroller).overflowX !== 'hidden' && scroller.scrollWidth > scroller.clientWidth + 1) || document.documentElement.scrollWidth > view.w + 1,
        // The diagram's height with every sign's live line short, then long. They must match,
        // or the whole diagram jumps when a line of news gets longer ("Nothing by hand yet"
        // becoming "Last: Tore down 8 Kettle Row, 3 people lost their homes").
        tall: (() => {
          const lines = [...document.querySelectorAll('#diagram .now')];
          const was = lines.map((p) => p.textContent);
          const height = (text) => { lines.forEach((p) => { p.textContent = text; }); return document.getElementById('diagram').offsetHeight; };
          const got = [height('Ok'), height('Last: Tore down 39 Willow Lane, 2 people lost their homes, and then a great deal more happened besides')];
          lines.forEach((p, i) => { p.textContent = was[i]; });
          return got;
        })(),
      };
    })())`));
    const narrow = width < 760;
    const short = Number(got.scale) <= HEIGHT_FLOOR + 1e-9 && got.bottom > got.view.h;
    const problems = [];
    if (!narrow && !short && got.bottom > got.view.h) problems.push(`the news ends at y=${got.bottom}, below the window`);
    if (got.cut.length) problems.push(`cut off: ${got.cut.join(', ')}`);
    if (!narrow && (got.diagram[0] < 0 || got.diagram[1] > got.view.w)) problems.push(`the diagram runs from x=${got.diagram[0]} to ${got.diagram[1]}`);
    if (!narrow && got.sideways) problems.push('it scrolls sideways');
    if (got.tall[0] !== got.tall[1]) problems.push(`the diagram is ${got.tall[0]} px tall with short live lines and ${got.tall[1]} px with long ones`);
    const note = `scale ${got.scale}, diagram ends at y=${got.diagram[2]}, news at y=${got.bottom}`;
    console.log(`${problems.length ? 'FAIL' : 'ok  '} ${size.padEnd(9)} ${note}${problems.length ? `: ${problems.join('; ')}` : ''}`);
    if (problems.length) failed++;
  } finally {
    await page.close();
  }
}
process.exit(failed ? 1 : 0);
