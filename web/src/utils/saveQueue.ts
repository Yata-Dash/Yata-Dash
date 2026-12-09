// utils/saveQueue.ts — settings saves from one tab, run one at a time and in
// order, kept free of the page so the ordering can be tested.

/** Runs tasks one after another. A task that fails doesn't stop the next. */
export class SaveQueue {
  private chain: Promise<void> = Promise.resolve();

  run<R>(task: () => Promise<R>): Promise<R> {
    const result = this.chain.then(task, task);
    this.chain = result.then(() => undefined, () => undefined);
    return result;
  }
}

const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v));

/** A settings page's saves. The form's Save and the instant toggles share one
 *  queue, and one baseline: the form's values when it opened, advanced as
 *  saves land. The form sends only what differs from it, so a tab open since
 *  before another tab changed something can't put the old value back (#94),
 *  and a toggle that lands joins it, so the form doesn't resend that toggle
 *  over another tab's later change. */
export class SettingsSaves<S extends object> {
  private readonly queue = new SaveQueue();
  private baseline: Partial<S> | null = null;

  /** The form opened (or was redrawn) showing these values. */
  opened(values: Partial<S>): void {
    this.baseline = clone(values);
  }

  /** The baseline as it stands; empty before the form has opened. */
  base(): Partial<S> {
    return this.baseline ?? {};
  }

  /** The settings in form that differ from the baseline. */
  changes(form: Partial<S>): Partial<S> {
    const base = this.base() as Record<string, unknown>;
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(form)) {
      if (JSON.stringify(v) !== JSON.stringify(base[k])) out[k] = v;
    }
    return out as Partial<S>;
  }

  /** A form save landed: what it sent is the baseline now. */
  landed(changes: Partial<S>): void {
    this.baseline = { ...this.base(), ...clone(changes) };
  }

  /** Correct one baseline value after a save (a key the server re-masked). */
  set<K extends keyof S>(key: K, value: S[K]): void {
    if (this.baseline) this.baseline[key] = value;
  }

  /** Run a form save in turn. It should read the form and call changes() at
   *  its turn, so it builds on every save queued before it. */
  run<R>(task: () => Promise<R>): Promise<R> {
    return this.queue.run(task);
  }

  /** Save a few settings straight away, queued behind the form's saves. On
   *  success apply runs, and they join the baseline if the form has opened,
   *  before the next queued save starts. */
  patch<C extends Partial<S>, R extends { ok: boolean }>(
    changes: C,
    send: (c: C) => Promise<R>,
    apply: (c: C) => void,
  ): Promise<R> {
    return this.run(async () => {
      const res = await send(changes);
      if (res.ok) {
        apply(changes);
        if (this.baseline) Object.assign(this.baseline, clone(changes));
      }
      return res;
    });
  }
}
