// utils/checkStatus.ts — how a Test or refresh outcome ranks and reads, kept
// free of the page so it can be tested.

import type { CheckResult, TrackerTestResult } from '../types';

/** The tracker answered, but Yata couldn't store what it sent: the channel
 *  works, and Yata's own storage needs attention. */
export const notStored = (c: CheckResult): boolean => c.status === 'ok' && c.detail === 'store_error';

/** Worst-first severity for the Test Status column. Sorting it alphabetically
 *  would be useless — the only reason to sort this column is "show me what's
 *  broken", so ascending puts failures at the top. A tracker's rank is that of
 *  its worst check, since one broken channel is what you want to see. A check
 *  whose result couldn't be stored sorts with the problems, not the healthy. */
export function testRank(res: TrackerTestResult | undefined): number {
  if (!res) return 3; // nothing known — after real problems, before healthy
  const rank = (c: CheckResult): number => {
    if (notStored(c)) return 1;
    switch (c.status) {
      case 'fail':           return 0;
      case 'not_configured': return 1;
      case 'blocked':        return 2;
      case 'ok':             return 5;
      case 'untested':       return 3;
      default:               return 4; // not_applicable / unknown
    }
  };
  return Math.min(rank(res.api), rank(res.scrape));
}

/** How a Test's toast words a channel and colours the whole: red if one
 *  failed, amber if one worked but couldn't be stored, else green. */
export function testToast(res: TrackerTestResult): { text: string; type: 'error' | 'warning' | 'success' } {
  const word = (c: CheckResult) => (notStored(c) ? 'ok, not stored' : c.status);
  const failed = res.api.status === 'fail' || res.scrape.status === 'fail';
  const unstored = notStored(res.api) || notStored(res.scrape);
  return {
    text: `API ${word(res.api)}, scrape ${word(res.scrape)}`,
    type: failed ? 'error' : unstored ? 'warning' : 'success',
  };
}
