/** Orders an editor's reads around its writes, so a snapshot that might
 *  predate a write is never installed as current. One write at a time (the
 *  caller checks `busy`); a read waits for a write in flight before it starts,
 *  and reads again if a write started while it was reading. */
export class WriteGate {
  private writing = false;
  private started = 0; // bumped as each write starts
  private done: Promise<unknown> = Promise.resolve(); // settles when the latest write has

  get busy(): boolean { return this.writing; }

  /** Runs one write. */
  async write<T>(start: () => Promise<T>): Promise<T> {
    this.writing = true;
    this.started++;
    const req = start();
    this.done = req.catch(() => undefined);
    try { return await req; } finally { this.writing = false; }
  }

  /** Reads a snapshot that no write overlapped. */
  async read<T>(fetch: () => Promise<T>): Promise<T> {
    for (;;) {
      if (this.writing) { await this.done; continue; }
      const seen = this.started;
      const res = await fetch();
      if (!this.writing && seen === this.started) return res;
    }
  }
}

/** What a write's reply says about the server: applied (2xx), refused before
 *  anything changed (4xx), or unknown — no reply, or a 5xx that a proxy may
 *  have sent after the server committed. */
export function writeOutcome(r: { ok: boolean; status: number }): 'applied' | 'refused' | 'unknown' {
  if (r.ok) return 'applied';
  if (r.status >= 400 && r.status < 500) return 'refused';
  return 'unknown';
}
