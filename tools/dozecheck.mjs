// Checks how the architecture page dozes in public mode, in a headless browser
// (nothing appears on screen), on a town started with PUBLIC_MODE=1 and a short
// STREAM_IDLE, for example:
//
//   docker run --rm -d --name undo-town-doze -p 127.0.0.1:8099:8080 -e PUBLIC_MODE=1 -e STREAM_IDLE=15s undo-town-demo
//   node tools/dozecheck.mjs --url http://127.0.0.1:8099 --idle 15 [--shots folder]
//
// It opens /architecture and leaves it alone. Once the recorder has said bye, the
// header and the news under the diagram must both say the page is dozing (not that
// the recorder is lost), and must keep saying it. Nothing on the page may offer
// psql. Then it moves the mouse: the page must be recording again, with the news
// back to ordinary. It exits non-zero if anything is wrong.
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { open, sleep } from './browser.mjs';

const args = process.argv.slice(2);
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const base = opt('url', 'http://127.0.0.1:8099');
const idle = Number(opt('idle', '15')) * 1000;
const shots = opt('shots', '');
if (shots) mkdirSync(shots, { recursive: true });

const page = await open({ width: 1366, height: 768 });
const look = () =>
  page.evaluate(`JSON.stringify({
    status: document.getElementById('status').textContent,
    statusState: document.getElementById('status').dataset.state,
    news: document.getElementById('news').dataset.state,
    first: document.getElementById('news-first').textContent,
    then: document.getElementById('news-then').textContent,
    text: document.body.innerText,
  })`).then(JSON.parse);
const shot = async (name) => {
  if (!shots) return;
  const { data } = await page.call('Page.captureScreenshot', { format: 'png' });
  writeFileSync(join(shots, name), Buffer.from(data, 'base64'));
};

const problems = [];
const expect = (ok, what) => {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}`);
  if (!ok) problems.push(what);
};

try {
  await page.call('Page.navigate', { url: `${base}/architecture` });
  await sleep(4000);
  let now = await look();
  expect(now.statusState === 'recording', `recording at first (status: ${now.status})`);
  expect(!/psql/.test(now.text), 'nothing on the page offers psql');

  await sleep(idle + 3000);
  for (let i = 0; i < 3; i++) {
    now = await look();
    expect(now.statusState === 'dozing', `header dozing after the idle time (${now.status})`);
    expect(now.news === 'dozing' && /^Dozing\./.test(now.first), `news dozing, not lost (${now.news}: ${now.first} ${now.then})`);
    if (i === 0) await shot('dozing.png');
    await sleep(1500);
  }
  expect(!/psql/.test(now.text), 'still nothing offers psql');

  await page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 300, y: 300 });
  await sleep(3000);
  now = await look();
  expect(now.statusState === 'recording', `recording again after a mouse move (${now.status})`);
  expect(now.news !== 'dozing' && now.news !== 'lost', `news ordinary again (${now.news}: ${now.first})`);
  await shot('awake.png');
} finally {
  await page.close();
}
if (problems.length) {
  console.error(`${problems.length} problem(s)`);
  process.exit(1);
}
console.log('all good');
