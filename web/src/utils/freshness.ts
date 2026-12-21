// utils/freshness.ts — telling the age of the data apart from the time of the
// last attempt to fetch it, kept free of the page so it can be tested.

/** "just now", "45s ago", "5m ago", "2h 3m ago" for a span in milliseconds. */
function fmtSpanAgo(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  return s < 10 ? 'just now'
    : s < 60 ? `${s}s ago`
    : s < 3600 ? `${Math.floor(s / 60)}m ago`
    : `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m ago`;
}

/** The dashboard's "Updated …" stamp (all times in ms). okAt is when Yata
 *  last refreshed (newestFetchMs), failedAt when the page last failed to reach
 *  Yata; 0 = none. A failure must not read as fresh data: the stamp keeps the
 *  last success and says the read since failed. null = nothing to say. */
export function refreshStamp(okAt: number, failedAt: number, now: number): { text: string; failed: boolean } | null {
  const failed = failedAt > okAt;
  if (!okAt) return failed ? { text: 'Refresh failed', failed } : null;
  return { text: `Updated ${fmtSpanAgo(now - okAt)}${failed ? ' — last refresh failed' : ''}`, failed };
}

/** When Yata last contacted a tracker (ms), from a stats answer read at
 *  readAt, for the "Updated …" stamp. 0 when it has contacted none (all typed
 *  in, say): the stamp then has nothing to say. Never later than readAt, so a
 *  server clock ahead of this one can't say "in 2m". */
export function newestFetchMs(stats: Record<string, { fetched_at?: number } | undefined>, readAt: number): number {
  let newest = 0;
  for (const s of Object.values(stats)) newest = Math.max(newest, s?.fetched_at ?? 0);
  return Math.min(newest * 1000, readAt);
}

interface StampStats {
  manual_entry?: boolean;
  api_updated_at?: number;
  fetched_at?: number;
  fields?: Record<string, { updated_at?: number; source?: string } | undefined>;
}

/** When a tracker's numbers are from (unix seconds), as the Detail header
 *  says it. Not fetched_at: that is the last attempt, success or not, and an
 *  API failing for a week was still "updated 5 minutes ago". The API's last
 *  answer, as the card footer shows it; for a tracker without an API, the
 *  newest stored field that isn't qui's: qui counts whether the site was read
 *  or not. */
export function dataStamp(s: StampStats | undefined, noApi: boolean): { label: 'manual' | 'api' | 'data' | 'never'; at: number; tried: number } {
  const tried = s?.fetched_at ?? 0;
  if (s?.manual_entry) return { label: 'manual', at: 0, tried: 0 };
  if (!noApi) return s?.api_updated_at ? { label: 'api', at: s.api_updated_at, tried } : { label: 'never', at: 0, tried };
  let newest = 0;
  for (const f of Object.values(s?.fields ?? {})) if (f?.source !== 'qui') newest = Math.max(newest, f?.updated_at ?? 0);
  return newest ? { label: 'data', at: newest, tried } : { label: 'never', at: 0, tried };
}

/** A view's data across reloads. A failed load keeps the last good answer
 *  while the view still asks the same question (key), marked stale, rather
 *  than blanking the charts; a failed load for a different question (another
 *  range, metric or tracker) shows nothing rather than the old answer. */
export class LastGood<T> {
  private kept: { key: string; data: T; at: number } | null = null;
  private lastFailed = false;

  /** Records a load's outcome; data is ignored unless ok. */
  take(key: string, ok: boolean, data: T | null | undefined, now = Date.now()): void {
    if (ok && data != null) {
      this.kept = { key, data, at: now };
      this.lastFailed = false;
      return;
    }
    this.lastFailed = true;
    if (this.kept && this.kept.key !== key) this.kept = null;
  }

  /** A load of key starts. An answer to another question (another range,
   *  say) is no answer to this one: it is dropped, with the failure, so the
   *  view says "Loading…" rather than showing the previous range's chart.
   *  Asking the same question again keeps both. */
  ask(key: string): void {
    if (this.kept?.key === key) return;
    this.kept = null;
    this.lastFailed = false;
  }

  /** What to show: the last good answer to the current question, or null. */
  get data(): T | null { return this.kept?.data ?? null; }
  /** The latest load failed. */
  get failed(): boolean { return this.lastFailed; }
  /** data is from an earlier load, because the latest failed. */
  get stale(): boolean { return this.lastFailed && this.kept !== null; }
  /** When data was loaded (ms), 0 when there is none. */
  get at(): number { return this.kept?.at ?? 0; }

  reset(): void {
    this.kept = null;
    this.lastFailed = false;
  }
}
