// utils/pace.ts — how long a pathway route should take, in words.
import { fmtEtaDays } from './format';

/** The time a route or path should take, from its pace estimate: account age
 *  is exact, stats are projected at their recent daily rate. null when there
 *  is no number to give. byPace: the stats set the time, so more effort
 *  shortens it. "+": something left can't be projected (a ratio, an upload
 *  count, a stat with no recent growth). */
export function paceTime(ageDays: number, paceDays: number | undefined, paceUnknown?: boolean): { text: string; byPace: boolean } | null {
  const pace = paceDays ?? -1;
  // Under half a day rounds to "0D": say it in words, or, as a floor with
  // something unprojectable beside it, give no number at all.
  const underADay = (byPace: boolean) => (paceUnknown ? null : { text: 'under a day', byPace });
  if (pace < 0) return ageDays >= 0.5 ? { text: `${fmtEtaDays(ageDays)}+`, byPace: false } : null;
  if (pace === 0) return null;
  const plus = paceUnknown ? '+' : '';
  if (ageDays > 0 && Math.abs(pace - ageDays) < 0.5) {
    return ageDays < 0.5 ? underADay(false) : { text: fmtEtaDays(ageDays) + plus, byPace: false };
  }
  if (pace < 0.5) return underADay(true);
  return { text: `≈ ${fmtEtaDays(pace)}${plus}`, byPace: true };
}

/** A requirement's or rank's wait, for its chip: under half a day reads
 *  "under a day" rather than "0D", and beside something unprojectable gives
 *  no number at all ("under a day+" would say nothing). null: no time. */
export function waitWords(days: number, unknown?: boolean): string | null {
  if (days < 0.5) return unknown ? null : 'under a day';
  return fmtEtaDays(days) + (unknown ? '+' : '');
}

export const PACE_TITLE = 'At your pace over the last 7 days: upload or seed more and it comes sooner.';
