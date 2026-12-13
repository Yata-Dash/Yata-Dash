// Run with `npm test` in web/.
// The Total Buffer card's number is upload − download over all trackers, an
// overview. Its 7-day change and sparkline follow each tracker's own buffer,
// as the tracker reports it (UNIT3D's is upload ÷ minimum ratio − download).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { aggDeltas, buildAggSeries } from '../src/utils/history.ts';
import type { HistoryPoint } from '../src/types.ts';

const DAY = 86400;
const at = (day: number, tracker_id: string, field: string, value: number): HistoryPoint =>
  ({ tracker_id, recorded_at: 1_800_000_000 + day * DAY, field, value } as HistoryPoint);

// alice and bob both report a buffer of upload ÷ 0.4 − download, as UNIT3D does.
const points: HistoryPoint[] = [
  at(0, 'alice', 'uploaded', 100), at(0, 'alice', 'downloaded', 50), at(0, 'alice', 'buffer', 200),
  at(0, 'bob', 'uploaded', 10), at(0, 'bob', 'downloaded', 5), at(0, 'bob', 'buffer', 20),
  at(7, 'alice', 'uploaded', 110), at(7, 'alice', 'downloaded', 52), at(7, 'alice', 'buffer', 223),
  at(7, 'bob', 'uploaded', 14), at(7, 'bob', 'downloaded', 5), at(7, 'bob', 'buffer', 30),
];

test("the buffer's 7-day change follows the trackers' own buffers", () => {
  assert.equal(aggDeltas(points).buffer, (223 - 200) + (30 - 20));
});

test("the buffer's sparkline sums the trackers' own buffers", () => {
  assert.deepEqual(buildAggSeries(points).buffer, [220, 253]);
});

test('with no buffer recorded, both fall back to upload minus download', () => {
  const old = points.filter(p => p.field !== 'buffer');
  assert.equal(aggDeltas(old).buffer, (110 - 100) - (52 - 50) + (14 - 10));
  assert.deepEqual(buildAggSeries(old).buffer, [55, 67]);
});
