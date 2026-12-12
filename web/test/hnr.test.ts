// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { hnrText, hnrView } from '../src/utils/hnr.ts';
import type { AppSettings, TrackerStatsResponse } from '../src/types.ts';

const stats = (fields: Record<string, unknown>) =>
  ({ fields: Object.fromEntries(Object.entries(fields).map(([k, value]) => [k, { value }])) }) as unknown as TrackerStatsResponse;
const settings = (s: Partial<AppSettings> = {}) => s as AppSettings;

test('a count above zero stays red, highlighted or not', () => {
  const v = hnrView(stats({ hit_and_runs: 3 }), settings());
  assert.equal(v.color, 'red');
  assert.equal(v.attention, false);
  assert.equal(hnrText(v), '3');
  assert.equal(hnrView(stats({ hit_and_runs: 0 }), settings()).color, 'green');
});

test('the server decides when hit and runs need attention', () => {
  const v = hnrView(stats({ hit_and_runs: 3, new_hit_and_runs: 1, hnr_attention: true }), settings({ hnr_highlight_days: 10 }));
  assert.equal(v.attention, true);
  assert.equal(v.tip, '1 new in the last 10 days');
});

test('active ones show beside the total', () => {
  const v = hnrView(stats({ hit_and_runs: 5, active_hit_and_runs: 1, hnr_attention: true }), settings());
  assert.equal(hnrText(v), '5 (1 active)');
  assert.equal(v.tip, '1 active of 5 in total');
  assert.equal(v.attention, true);
});

test('turning the highlight off turns off the red and the highlight', () => {
  const v = hnrView(stats({ hit_and_runs: 2, hnr_attention: true }), settings({ highlight_hnr: false }));
  assert.equal(v.color, 'text3');
  assert.equal(v.attention, false);
});
