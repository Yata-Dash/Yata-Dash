// utils/inflight.ts — guards for replies that arrive after the page moved on,
// kept free of the page so they can be tested.

/** One call at a time: a call made while one is in flight is dropped, not
 *  queued. For actions where a second click or Enter is a mistake, such as
 *  creating an API token: each extra call would make another token whose
 *  one-time reveal the next one replaces. */
export class OneAtATime {
  private busy = false;

  get running(): boolean { return this.busy; }

  /** Runs fn unless a call is still running; resolves to fn's result, or to
   *  undefined when the call was dropped. */
  async run<T>(fn: () => Promise<T>): Promise<T | undefined> {
    if (this.busy) return undefined;
    this.busy = true;
    try { return await fn(); } finally { this.busy = false; }
  }
}

/** Tells a reply whether the view that asked for it is still the one open:
 *  `open()` when the view is (re)filled, `close()` when it goes away,
 *  `ticket()` when a request leaves, and `current(t)` when its reply arrives.
 *  A reply for a view since replaced or closed is dropped rather than painted
 *  into the new one, or into one nobody can see. */
export class Generation {
  private n = 0;

  open(): number { return ++this.n; }
  close(): void { this.n++; }
  ticket(): number { return this.n; }
  current(ticket: number): boolean { return ticket === this.n; }
}
