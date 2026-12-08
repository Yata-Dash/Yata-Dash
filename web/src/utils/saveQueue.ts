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

/** Queue a patch. A function is evaluated when this save's turn comes, so an
 *  edit builds on what the saves queued before it left rather than on what
 *  the page showed earlier; returning null means nothing is left to change,
 *  and then nothing is sent and the result is null. apply runs after a
 *  successful send and before the next queued save starts. */
export function queuePatch<C extends object, R extends { ok: boolean }>(
  queue: SaveQueue,
  changes: C | (() => C | null),
  send: (c: C) => Promise<R>,
  apply: (c: C) => void,
): Promise<R | null> {
  return queue.run(async () => {
    const c = typeof changes === 'function' ? changes() : changes;
    if (c === null) return null;
    const res = await send(c);
    if (res.ok) apply(c);
    return res;
  });
}
