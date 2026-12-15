// The Worker in front of the town. One container, shared by every visitor, woken only by a click, and
// put to sleep for the rest of the month once it has been awake for AWAKE_HOURS_PER_MONTH.
import { Container } from '@cloudflare/containers';
import { nextMonth, route, started, stopped, timeLeft, type Ledger } from './plan.ts';
import { sleepingPage } from './pages.ts';

type Env = {
  TOWN: DurableObjectNamespace<Town>;
  AWAKE_HOURS_PER_MONTH: string;
};

const LEDGER = 'undo-town:ledger';
const EMPTY: Ledger = { month: '', awakeMs: 0, since: null };

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json', 'cache-control': 'no-store' } });

export class Town extends Container<Env> {
  defaultPort = 8080;
  // A page left open closes its live stream after STREAM_IDLE, so a town nobody uses sleeps a minute after that.
  sleepAfter = '6m';
  enableInternet = false; // the town needs nothing from outside
  envVars = { PUBLIC_MODE: '1', BEHIND_PROXY: '1', STREAM_IDLE: '5m' };

  private hours() {
    const hours = Number(this.env.AWAKE_HOURS_PER_MONTH);
    return hours > 0 ? hours : 20;
  }

  private async ledger(): Promise<Ledger> {
    return (await this.ctx.storage.get<Ledger>(LEDGER)) ?? EMPTY;
  }

  private save(ledger: Ledger) {
    return this.ctx.storage.put(LEDGER, ledger);
  }

  override async onStart() {
    await this.save(started(await this.ledger(), Date.now()));
  }

  override async onStop() {
    await this.save(stopped(await this.ledger(), Date.now()));
  }

  /** Whether the container is up, after settling the ledger if it went down without onStop being heard. */
  private async settle(now: number) {
    let state;
    try {
      state = await this.getState();
    } catch (error) {
      // Without the container's state, the safe answer is the sleeping page: it costs nothing.
      console.error('Could not read the container state', error);
      return { awake: false, ledger: await this.ledger() };
    }
    const awake = state.status === 'running' || state.status === 'healthy';
    let ledger = await this.ledger();
    if (!awake && ledger.since !== null) {
      ledger = stopped(ledger, Math.min(now, Math.max(ledger.since, state.lastChange)));
      await this.save(ledger);
    }
    return { awake, ledger };
  }

  override async fetch(request: Request): Promise<Response> {
    const now = Date.now();
    let { awake, ledger } = await this.settle(now);
    const left = timeLeft(ledger, now, this.hours());
    if (awake && left === 0) {
      await this.stop();
      awake = false;
    }
    const resumes = new Date(nextMonth(now)).toISOString();
    const headers = request.headers;
    const way = route({
      method: request.method,
      path: new URL(request.url).pathname,
      accept: headers.get('accept') ?? '',
      fetchSite: headers.get('sec-fetch-site'),
      origin: headers.get('origin'),
      host: new URL(request.url).host,
      awake,
    });

    switch (way) {
      case 'status':
        return json({ awake, minutesLeft: Math.floor(left / 60_000), resumes: left > 0 ? null : resumes });
      case 'wake':
        if (awake) return json({ awake: true });
        if (left === 0) return json({ awake: false, resumes }, 429);
        try {
          await this.startAndWaitForPorts();
        } catch (error) {
          console.error('The town would not wake', error);
          return json({ awake: false, error: 'The town would not wake.' }, 503);
        }
        return json({ awake: true });
      case 'forbidden':
        return json({ error: 'Only the page on this site can wake the town.' }, 403);
      case 'not-allowed':
        return new Response(null, { status: 405, headers: { allow: 'POST' } });
      case 'town':
        return this.containerFetch(request);
      case 'asleep-page':
        return new Response(request.method === 'HEAD' ? null : sleepingPage(left > 0 ? null : resumes), {
          headers: {
            'content-type': 'text/html; charset=utf-8',
            'cache-control': 'no-store',
            'content-security-policy': "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
            'x-content-type-options': 'nosniff',
            'referrer-policy': 'no-referrer',
          },
        });
      case 'asleep-api':
        return json({ asleep: true, wake: '/' }, 503);
    }
  }
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    return env.TOWN.getByName('town').fetch(request);
  },
} satisfies ExportedHandler<Env>;
