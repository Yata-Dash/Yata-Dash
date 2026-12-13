// Run with `npm test` in web/.
// The Total Buffer card's number is upload − download summed over trackers;
// its 7-day change and sparkline must be the same quantity, not the trackers'
// reported buffers, which mean different things.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { aggDeltas, buildAggSeries } from '../src/utils/history.ts';
import type { HistoryPoint } from '../src/types.ts';

const DAY = 86400;
const at = (day: number, tracker_id: string, field: string, value: number): HistoryPoint =>
  ({ tracker_id, recorded_at: 1_800_000_000 + day * DAY, field, value } as HistoryPoint);

// alice reports a buffer of upload ÷ 0.4 − download, as UNIT3D does; bob none.
const points: HistoryPoint[] = [
  at(0, 'alice', 'uploaded', 100), at(0, 'alice', 'downloaded', 50), at(0, 'alice', 'buffer', 200),
  at(0, 'bob', 'uploaded', 10), at(0, 'bob', 'downloaded', 5),
  at(7, 'alice', 'uploaded', 110), at(7, 'alice', 'downloaded', 52), at(7, 'alice', 'buffer', 223),
  at(7, 'bob', 'uploaded', 14), at(7, 'bob', 'downloaded', 5),
];

test("the buffer's 7-day change is the change in upload minus download", () => {
  assert.equal(aggDeltas(points).buffer, (110 - 100) - (52 - 50) + (14 - 10));
});

test("the buffer's sparkline is upload minus download at each point", () => {
  const agg = buildAggSeries(points);
  assert.deepEqual(agg.buffer, agg.up.map((v, i) => v - agg.down[i]));
  assert.deepEqual(agg.buffer, [55, 67]);
});
