// utils/pace.ts — how long a pathway route should take, in words.
import { fmtEtaDays } from './format';

/** The time a route or path should take, from its pace estimate: account age
 *  is exact, stats are projected at their recent daily rate. null when there
 *  is no number to give. byPace: the stats set the time, so more effort
 *  shortens it. "+": something left can't be projected (a ratio, an upload
 *  count, a stat with no recent growth). */
export function paceTime(ageDays: number, paceDays: number | undefined, paceUnknown?: boolean): { text: string; byPace: boolean } | null {
  const pace = paceDays ?? -1;
  if (pace < 0) return ageDays > 0 ? { text: `${fmtEtaDays(ageDays)}+`, byPace: false } : null;
  if (pace === 0) return null;
  const plus = paceUnknown ? '+' : '';
  if (Math.abs(pace - ageDays) < 0.5) return { text: fmtEtaDays(ageDays) + plus, byPace: false };
  return { text: `≈ ${fmtEtaDays(pace)}${plus}`, byPace: true };
}

export const PACE_TITLE = 'At your pace over the last 7 days: upload or seed more and it comes sooner.';
