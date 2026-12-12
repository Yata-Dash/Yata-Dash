// Hit and runs: how many, how many are still open, and whether they need
// looking at now. The server decides "now" (internal/stats/hnr.go): while a
// tracker reports open ones, or for a set number of days after a lifetime
// count goes up. The number itself stays red whenever it is above zero.
import type { AppSettings, TrackerStatsResponse } from '../types';
import { fieldOf, numOf } from '../state';

export interface HnRView {
  total: number | null;
  /** Open hit and runs, where the tracker reports them apart. */
  active: number | null;
  /** Colour of the count: red above zero, unless the highlight is off. */
  color: 'green' | 'red' | 'text3';
  /** Highlight the tracker: open ones, or a recent rise. */
  attention: boolean;
  tip: string;
}

export function hnrView(stats: TrackerStatsResponse | undefined, settings: AppSettings): HnRView {
  const total = numOf(stats, 'hit_and_runs');
  const active = numOf(stats, 'active_hit_and_runs');
  const rise = numOf(stats, 'new_hit_and_runs');
  const on = settings.highlight_hnr !== false;
  const days = settings.hnr_highlight_days || 7;
  const tip: string[] = [];
  if (active !== null) tip.push(`${active} active of ${total ?? 0} in total`);
  if (rise) tip.push(`${rise} new in the last ${days} day${days === 1 ? '' : 's'}`);
  return {
    total,
    active,
    color: (total ?? 0) < 1 ? 'green' : on ? 'red' : 'text3',
    attention: on && fieldOf(stats, 'hnr_attention')?.value === true,
    tip: tip.join('\n'),
  };
}

/** The count, with the open ones after it where the tracker reports them. */
export function hnrText(v: HnRView): string {
  const n = String(v.total ?? 0);
  return v.active !== null ? `${n} (${v.active} active)` : n;
}
