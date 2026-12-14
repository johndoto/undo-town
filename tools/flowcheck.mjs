// Checks that the architecture page shows the town's real changes, the way a visitor
// would see it with the page open beside the town. Two headless browsers (nothing
// appears on screen): one on the town page, one on the architecture page.
//
//   node tools/flowcheck.mjs [--url http://127.0.0.1:8090] [--project undo-town] [--shots folder]
//
// What it does, for real, on the town it is pointed at:
//   1. watches the running town for a while: every record the live stream brings
//      must travel the whole road, Postgres > change feed > history files > live
//      stream > page, with none only counted as "too fast to draw",
//   2. deletes a tree in psql (docker compose -p <project> exec db psql): it must
//      travel from "You" through Postgres to the page,
//   3. clicks Undo in the undo bar on the town page: a packet must go from the page
//      through undo to Postgres, and the undo's own record must then come back
//      round to the page,
//   4. clicks Pause on the town page: the flow must go quiet, nothing may move, and
//      the page must say it is waiting for changes,
//   5. deletes another tree in psql while paused (it must still travel), clicks
//      Undo again, then clicks Resume and sees the townsfolk travel again.
// It leaves the town as it found it, except for two trees deleted and put back.
// It exits non-zero if anything didn't happen. Needs Node 22 or newer and Docker.
import { execFileSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { open, sleep } from './browser.mjs';

const args = process.argv.slice(2);
const opt = (name, otherwise) => (args.includes(`--${name}`) ? args[args.indexOf(`--${name}`) + 1] : otherwise);
const base = opt('url', 'http://127.0.0.1:8090');
const project = opt('project', 'undo-town');
const shots = opt('shots', '');
if (shots) mkdirSync(shots, { recursive: true });

// The order of the stops on each journey, as the visitor should see them.
const TRIP = {
  townsfolk: ['townsfolk', 'postgres', 'feed', 'history', 'stream', 'page'],
  hand: ['you', 'postgres', 'feed', 'history', 'stream', 'page'],
  back: ['postgres', 'feed', 'history', 'stream', 'page'],
  undo: ['page', 'undo', 'postgres'],
};

let failures = 0;
const check = (ok, what) => {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}`);
  if (!ok) failures += 1;
};

function psql(sql) {
  return execFileSync('docker', ['compose', '-p', project, 'exec', '-T', 'db', 'psql', '-U', 'town', '-d', 'town', '-qAt', '-c', sql], { encoding: 'utf8' }).trim();
}

const town = await open({ width: 960, height: 900 });
const how = await open({ width: 960, height: 900 });
let resumeAtEnd = false;
try {
  await town.call('Page.navigate', { url: base });
  await how.call('Page.navigate', { url: `${base}/architecture` });
  await sleep(3000);
  if (!(await how.evaluate('!!document.querySelector("#b-postgres")'))) throw new Error('no architecture page: is the town running?');
  // What the diagram did, and what the live stream brought, as seen from the page.
  await how.evaluate(`(() => {
    window.trips = [];
    document.getElementById('diagram').addEventListener('reached', (e) => trips.push({ ...e.detail, at: performance.now() }));
    window.seen = [];
    const s = new EventSource('/api/events?after=now');
    s.addEventListener('record', (e) => { const r = JSON.parse(e.data); seen.push({ seq: r.seq, kind: r.kind, townsfolk: !!r.townsfolk, undoes: r.undoes || 0, at: performance.now() }); });
    s.addEventListener('reload', (e) => seen.push({ seq: Number(e.data), kind: 'big', at: performance.now() }));
    return true;
  })()`);
  const now = () => how.evaluate('performance.now()');
  const trips = (from = 0) => how.evaluate(`trips.filter((t) => t.at >= ${from})`);
  const seen = (from = 0) => how.evaluate(`seen.filter((r) => r.at >= ${from})`);
  const shoot = async (page, name) => {
    if (!shots) return;
    const { data } = await page.call('Page.captureScreenshot', { format: 'png' });
    writeFileSync(join(shots, `${name}.png`), Buffer.from(data, 'base64'));
  };
  // stopsOf lists the stops one dot reached, in order.
  const stopsOf = (all, kind, seq) => all.filter((t) => t.kind === kind && t.seq === seq).map((t) => t.stop);
  const waitFor = async (what, test, seconds = 30) => {
    for (let i = 0; i < seconds * 4; i++) {
      const v = await test();
      if (v) return v;
      await sleep(250);
    }
    check(false, `gave up waiting for ${what}`);
    return null;
  };

  const folk = await how.evaluate('fetch("/api/townsfolk").then((r) => r.json())');
  if (folk.paused) {
    console.log('The townsfolk were paused; resuming them for the check, and pausing them again at the end.');
    await how.evaluate('fetch("/api/townsfolk/resume", { method: "POST" })');
    resumeAtEnd = false;
  } else resumeAtEnd = true;

  // 1. Ordinary life.
  const t1 = await now();
  await sleep(20_000);
  const t1end = await now();
  await sleep(9000); // the last ones finish their trip
  const life = (await seen(t1)).filter((r) => r.at < t1end && r.townsfolk);
  const all1 = await trips(t1);
  const whole = life.filter((r) => stopsOf(all1, 'townsfolk', r.seq).join('>') === TRIP.townsfolk.join('>'));
  check(life.length >= 5, `the townsfolk made changes while watched (${life.length} in 20 s)`);
  check(whole.length === life.length, `each one travelled townsfolk > Postgres > change feed > history files > live stream > page (${whole.length} of ${life.length})`);
  const skipped = await how.evaluate('document.getElementById("news-then").textContent');
  check(!/too fast to draw/.test(skipped), 'none was only counted as too fast to draw');

  // 2. A DELETE typed in psql.
  const t2 = await now();
  const tree = psql('DELETE FROM trees WHERE id = (SELECT max(id) FROM trees) RETURNING id');
  console.log(`     psql: deleted tree ${tree}`);
  const hand = await waitFor('the psql change on the stream', async () => (await seen(t2)).find((r) => r.kind === 'change' && !r.townsfolk));
  if (hand) {
    await waitFor('the psql change to reach the history files', async () => stopsOf(await trips(t2), 'hand', hand.seq).includes('history'), 15);
    await shoot(how, '1-psql-travelling');
    const said = await how.evaluate('document.getElementById("news-first").textContent');
    check(said.startsWith("Somebody's doing"), `while it travels, the news is about it, not the townsfolk: "${said}"`);
    await waitFor('the psql change to reach the page', async () => stopsOf(await trips(t2), 'hand', hand.seq).includes('page'), 20);
    check(stopsOf(await trips(t2), 'hand', hand.seq).join('>') === TRIP.hand.join('>'), `the psql DELETE (record ${hand.seq}) travelled You > Postgres > change feed > history files > live stream > page`);
  }

  // 3. Undo, clicked in the bar on the town page.
  const undoIt = async (seq, label) => {
    const ready = await waitFor('the undo bar on the town page', () => town.evaluate('(() => { const b = document.querySelector("#oops .undo"); return !!b && !document.getElementById("oops").hidden && !b.hidden && !b.disabled; })()'), 10);
    if (!ready) return;
    await shoot(town, `${label}-town-bar`);
    const t = await now();
    await town.evaluate('document.querySelector("#oops .undo").click()');
    await waitFor('the undo to leave the page', async () => stopsOf(await trips(t), 'undo', seq).includes('undo'), 10);
    await shoot(how, `${label}-undo-travelling`);
    const said = await how.evaluate('document.getElementById("news-first").textContent');
    check(said.startsWith('Undo pressed'), `while the undo travels, the news is about it: "${said}"`);
    const back = await waitFor('the undo\'s own record', async () => (await seen(t)).find((r) => r.undoes === seq), 15);
    await waitFor('the undo\'s record to reach the page', async () => back && stopsOf(await trips(t), 'back', back.seq).includes('page'), 30);
    const all = await trips(t);
    check(stopsOf(all, 'undo', seq).join('>') === TRIP.undo.join('>'), `Undo for record ${seq} went page > undo > Postgres`);
    if (back) {
      check(stopsOf(all, 'back', back.seq).join('>') === TRIP.back.join('>'), `and its record ${back.seq} came back Postgres > change feed > history files > live stream > page`);
      const sent = all.find((x) => x.kind === 'undo' && x.seq === seq && x.stop === 'postgres');
      const came = all.find((x) => x.kind === 'back' && x.seq === back.seq && x.stop === 'postgres');
      check(sent && came && sent.at <= came.at, 'it came back only after the undo reached Postgres');
    }
    await shoot(how, `${label}-undo-back`);
  };
  if (hand) await undoIt(hand.seq, '2');

  // 4. Pause.
  await town.evaluate('document.getElementById("hush").click()');
  await waitFor('the townsfolk to be paused', () => how.evaluate('fetch("/api/townsfolk").then((r) => r.json()).then((f) => f.paused)'), 10);
  const t4 = await now();
  const quiet = await waitFor('the page to say it is waiting', () => how.evaluate('document.getElementById("news").dataset.state === "waiting"'), 40);
  const t4quiet = await now();
  if (quiet) {
    await sleep(8000);
    const moved = await trips(t4quiet);
    const late = (await seen(t4 + 1000)).filter((r) => r.townsfolk);
    const words = await how.evaluate('document.getElementById("news").innerText');
    await shoot(how, '3-paused-waiting');
    check(late.length === 0, `no townsfolk changes reached the page after the pause (${late.length})`);
    check(moved.length === 0, `nothing moved on the diagram for 8 s once quiet (${moved.length} stops reached)`);
    check(/Waiting for changes/.test(words) && /paused/.test(words), `the page says it is waiting: "${words.replace(/\s+/g, ' ').trim()}"`);
    check(await how.evaluate('document.getElementById("b-townsfolk").classList.contains("paused")'), 'the townsfolk sign shows they are paused');
  }

  // 5. psql still travels while paused, and so does Undo.
  const t5 = await now();
  const tree2 = psql('DELETE FROM trees WHERE id = (SELECT max(id) FROM trees) RETURNING id');
  console.log(`     psql: deleted tree ${tree2} while paused`);
  const hand2 = await waitFor('the paused psql change on the stream', async () => (await seen(t5)).find((r) => r.kind === 'change' && !r.townsfolk));
  if (hand2) {
    await waitFor('the paused psql change to reach the page', async () => stopsOf(await trips(t5), 'hand', hand2.seq).includes('page'), 20);
    check(stopsOf(await trips(t5), 'hand', hand2.seq).join('>') === TRIP.hand.join('>'), `while paused, the psql DELETE (record ${hand2.seq}) still travelled to the page`);
    await undoIt(hand2.seq, '4');
  }
  await town.evaluate('document.getElementById("hush").click()');
  const t6 = await now();
  const again = await waitFor('the townsfolk to travel again after Resume', async () => (await trips(t6)).find((t) => t.kind === 'townsfolk' && t.stop === 'page'), 40);
  check(!!again, 'after Resume, the townsfolk\'s changes travel again');
  await shoot(how, '5-resumed');
  if (!resumeAtEnd) await how.evaluate('fetch("/api/townsfolk/pause", { method: "POST" })');
} finally {
  await town.close();
  await how.close();
}
console.log(failures ? `${failures} check(s) failed.` : 'Every check passed.');
process.exit(failures ? 1 : 0);
