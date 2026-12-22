// Run with `npm test` in web/.
// Which ranks are ahead and which is next, against the cases the server's
// /api/standing is tested with too (internal/api/goal_test.go).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import type { GroupDef, Tracker, TrackerStatsResponse } from '../src/types';
import { openPage } from './page.ts';

openPage(() => undefined);
const { rankOutlook, ranksAhead } = await import('../src/views/coach.ts');

interface NextCase {
  why: string; joined_days_ago: number; stats: Record<string, string>; from_qui?: string[];
  rank: string | null; met?: number; total?: number;
}
const cases = JSON.parse(readFileSync(new URL('../../internal/api/testdata/next_rank.json', import.meta.url), 'utf8')) as
  { ladder: GroupDef[]; ahead: { held: string; ranks: string[]; why?: string }[]; next: NextCase[] };
const tracker = { id: 'alpha', name: 'Alpha', def_key: 'madeup', targets: {} } as unknown as Tracker;

test('the ranks ahead are those after the one held, on its own ladder', () => {
  assert.ok(cases.ahead.length);
  for (const c of cases.ahead) {
    assert.deepEqual(ranksAhead(cases.ladder, c.held).map(g => g.name), c.ranks, c.why ?? c.held);
  }
});

test('the next rank is the first ahead not yet earned', () => {
  assert.ok(cases.next.length);
  for (const c of cases.next) {
    const fields = {
      join_date: { value: new Date(Date.now() - c.joined_days_ago * 86400_000).toISOString().slice(0, 10), source: 'api' },
      ...Object.fromEntries(Object.entries(c.stats).map(([k, value]) => [k, { value, source: c.from_qui?.includes(k) ? 'qui' : 'api' }])),
    };
    const stats = { ok: true, rates: {}, fields } as unknown as TrackerStatsResponse;
    const next = ranksAhead(cases.ladder, c.stats['group']!).map(g => rankOutlook(g, tracker, stats)).find(o => !o.met);
    assert.equal(next?.def.name ?? null, c.rank, c.why);
    if (!next) continue;
    // A rank's alternatives count as one requirement, met once one of them is.
    const alternatives = next.def.requirements?.any_of?.length ? 1 : 0;
    const met = next.rows.filter(r => !r.unavailable && r.pct >= 100).length + (alternatives && !next.anyOf.length ? 1 : 0);
    assert.deepEqual([met, next.rows.length + alternatives], [c.met, c.total], c.why);
  }
});
