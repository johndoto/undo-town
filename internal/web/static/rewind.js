// Looking back. Rewind asks the recorder for the town as it was and remembers which
// moment is in view. It only ever asks (GET). Nothing here can change the live town.

export class Rewind {
  // on = {
  //   show(tables, moment, quiet)  a moment has arrived, and should be shown
  //   live()                       back to now
  //   failed(moment)               it couldn't be had, and moment.problem says why
  // }
  constructor(on, tablesOf) {
    this.on = on;
    this.tablesOf = tablesOf; // turns the answer into { name: Map }
    this.past = null; // { time, seq, text } while looking back. seq comes with the answer.
    this.next = null; // the question to ask as soon as the last one is answered
    this.busy = false;
  }

  // to goes to a moment in time. Dragging calls this far more often than there are
  // answers, so only one question is out at a time and the newest one goes next.
  to(time) {
    this.past = { ...this.past, time };
    return this.ask({ query: `at=${Math.round(time)}`, time, quiet: true });
  }

  // step goes a number of changes back or forward, from the moment in view or else
  // from record newest.
  step(by, newest) {
    if (!this.past && by > 0) return undefined;
    const from = this.past ? this.past.seq : newest;
    if (!from) return undefined; // still waiting for where we are
    return this.ask({ query: `seq=${from}&step=${by}`, by });
  }

  // goto goes to the moment just after a record.
  goto(seq) {
    return this.ask({ query: `seq=${seq}&step=0` });
  }

  live() {
    this.next = null;
    this.turn = {}; // an answer that is still on its way has come too late
    if (!this.past) return;
    this.past = null;
    this.on.live();
  }

  async ask(question) {
    this.next = question;
    if (this.busy) return;
    this.busy = true;
    while (this.next) {
      const { query, time, by, quiet } = this.next;
      this.next = null;
      const { turn } = this;
      try {
        const res = await fetch(`/api/state?${query}`);
        if (!res.ok) throw new Error((await res.text()).trim());
        const state = await res.json();
        if (turn !== this.turn) continue;
        if (by > 0 && state.newest) {
          this.live();
          continue;
        }
        // While dragging, the slider may be further along than this answer.
        const newer = this.next?.time;
        this.past = { time: newer ?? time ?? state.time, seq: state.seq, text: state.last?.text ?? '' };
        this.on.show(this.tablesOf(state), this.past, Boolean(quiet));
      } catch (err) {
        if (turn !== this.turn || !this.past) continue; // in the live town the status at the top says it
        // fetch itself throws a TypeError, with a text that says little.
        this.past = { ...this.past, problem: err instanceof TypeError ? "The recorder doesn't answer. Is it still running?" : err.message };
        this.on.failed(this.past);
      }
    }
    this.busy = false;
  }
}
