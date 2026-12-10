// A target's editors (the Edit panel and the dashboard's popover) offer the
// stats a tracker reports, and store back what they showed.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildAvailableTargetSpecs, normalizeTargetValue, targetDisplayValue, targetSpecFor } from '../src/utils/targets.ts';
import type { Tracker, TrackerStatsResponse } from '../src/types';

const tracker = (extra: Partial<Tracker> = {}) => ({ id: 't1', name: 'T', ...extra }) as Tracker;
const stats = (fields: Record<string, unknown>) => ({
  fields: Object.fromEntries(Object.entries(fields).map(([k, value]) => [k, { value }])),
}) as unknown as TrackerStatsResponse;
const keys = (t: Tracker, resp?: TrackerStatsResponse) => buildAvailableTargetSpecs(t, resp).map(s => s.key);

test('a tracker offers the stats it reports, and monthly uploads always', () => {
  assert.deepEqual(keys(tracker(), stats({ uploaded: '5.00 TiB', uploads_approved: 3, seeding: 0 })),
    ['uploaded', 'total_uploads', 'monthly_uploads', 'seeding']);
});

test('before it reports anything, every common target is offered', () => {
  const all = keys(tracker());
  assert.ok(all.includes('days') && all.includes('avg_seed') && all.includes('bonus_points'), all.join());
  assert.deepEqual(keys(tracker(), stats({})), all);
});

test('a join date, reported or typed in, offers account age', () => {
  assert.ok(!keys(tracker(), stats({ uploaded: 1 })).includes('days'));
  assert.ok(keys(tracker(), stats({ uploaded: 1, join_date: '2024-01-01' })).includes('days'));
  assert.ok(keys(tracker({ join_date: '2024-01-01' }), stats({ uploaded: 1 })).includes('days'));
});

test("a tracker's own number is offered; text and identity are not", () => {
  assert.deepEqual(
    keys(tracker(), stats({ ratio: 1, fl_tokens: '1,204', username: '42', group: 'User', internal_group: 'Staff', active_event: '2x' })),
    ['ratio', 'monthly_uploads', 'fl_tokens']);
});

test('a target on a stat no longer reported keeps its label', () => {
  const none = buildAvailableTargetSpecs(tracker(), stats({ ratio: 1 }));
  assert.equal(targetSpecFor('days', none).label, 'Account Age');
  assert.equal(targetSpecFor('avg_seed', none).placeholder, 'e.g. 3M or 90D');
  assert.equal(targetSpecFor('fl_tokens', none).label, 'Fl Tokens');
});

test('an age or seed time saved as it was shown is unchanged', () => {
  for (let days = 1; days <= 4000; days++) {
    const shown = targetDisplayValue('days', String(days));
    assert.equal(normalizeTargetValue('days', shown), String(days), `${days} days shown as ${shown}`);
  }
  const minute = 60, hour = 3600, day = 86400;
  for (const secs of [45, minute, 30 * minute, hour, day - 1, day, 7 * day, 30 * day, 61 * day, 365 * day, 400 * day + 5 * hour + 7 * minute + 9]) {
    const shown = targetDisplayValue('avg_seed', String(secs));
    assert.equal(normalizeTargetValue('avg_seed', shown), String(secs), `${secs} s shown as ${shown}`);
  }
});

test('an unreadable or empty value is no target; other stats are kept as typed', () => {
  for (const raw of ['', '   ']) assert.equal(normalizeTargetValue('uploaded', raw), null);
  assert.equal(normalizeTargetValue('days', 'soon'), null);
  assert.equal(normalizeTargetValue('avg_seed', 'ages'), null);
  assert.equal(normalizeTargetValue('total_seedtime', '700D'), String(700 * 86400));
  assert.equal(targetDisplayValue('total_seedtime', String(700 * 86400)), '1Y 11M 5D');
  assert.equal(normalizeTargetValue('uploaded', ' 5 TiB '), '5 TiB');
  assert.equal(normalizeTargetValue('days', '1Y 6M'), '545');
});
