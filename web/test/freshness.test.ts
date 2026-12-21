// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { dataStamp, LastGood, newestFetchMs, refreshStamp } from '../src/utils/freshness.ts';

const MIN = 60_000;

test('a failed refresh keeps the last success and says it failed', () => {
  const now = 100 * MIN;
  assert.deepEqual(refreshStamp(now - 5 * MIN, 0, now), { text: 'Updated 5m ago', failed: false });
  // Failed a minute ago: the data is still five minutes old.
  assert.deepEqual(refreshStamp(now - 5 * MIN, now - MIN, now), { text: 'Updated 5m ago — last refresh failed', failed: true });
  // A success after the failure clears it.
  assert.deepEqual(refreshStamp(now - MIN, now - 5 * MIN, now), { text: 'Updated 1m ago', failed: false });
  assert.deepEqual(refreshStamp(0, now - MIN, now), { text: 'Refresh failed', failed: true });
  assert.equal(refreshStamp(0, 0, now), null);
});

test('the data stamp is the last answer, not the last attempt', () => {
  // API failing for a week, attempted a minute ago.
  assert.deepEqual(dataStamp({ api_updated_at: 1000, fetched_at: 9000 }, false), { label: 'api', at: 1000, tried: 9000 });
  assert.deepEqual(dataStamp({ fetched_at: 9000 }, false), { label: 'never', at: 0, tried: 9000 });
  assert.deepEqual(dataStamp({ manual_entry: true, fetched_at: 9000 }, false), { label: 'manual', at: 0, tried: 0 });
  // No API: the newest stored field.
  const scraped = { fetched_at: 9000, fields: { ratio: { updated_at: 700 }, uploaded: { updated_at: 800 } } };
  assert.deepEqual(dataStamp(scraped, true), { label: 'data', at: 800, tried: 9000 });
  assert.deepEqual(dataStamp({ fetched_at: 9000, fields: {} }, true), { label: 'never', at: 0, tried: 9000 });
  // What qui counted since says nothing about when the site was read.
  const withQui = { ...scraped, fields: { ...scraped.fields, qui_unregistered: { updated_at: 8900, source: 'qui' } } };
  assert.deepEqual(dataStamp(withQui, true), { label: 'data', at: 800, tried: 9000 });
});

test('a failed reload keeps the last good answer, marked stale', () => {
  const v = new LastGood<string>();
  v.take('t1|90d', true, 'series', 1000);
  v.take('t1|90d', false, null, 2000);
  assert.equal(v.data, 'series');
  assert.equal(v.stale, true);
  assert.equal(v.at, 1000);
  v.take('t1|90d', true, 'newer', 3000);
  assert.equal(v.stale, false);
  assert.equal(v.data, 'newer');
});

test('a failed load for another question shows nothing, not the old answer', () => {
  const v = new LastGood<string>();
  v.take('t1|90d', true, '90 days', 1000);
  v.take('t1|1y', false, null, 2000);
  assert.equal(v.data, null);
  assert.equal(v.failed, true);
  assert.equal(v.stale, false);
});

test('a first load that fails is failed, not loading', () => {
  const v = new LastGood<string>();
  assert.equal(v.failed, false);
  v.take('t1|90d', false, undefined);
  assert.equal(v.failed, true);
  assert.equal(v.data, null);
  v.reset();
  assert.equal(v.failed, false);
});

test('asking another question drops the old answer while the new one loads', () => {
  const v = new LastGood<string>();
  v.take('t1|90d', true, '90 days', 1000);
  v.ask('t1|90d');                // the same question again: keep showing it
  assert.equal(v.data, '90 days');
  v.ask('t1|1y');                 // another range: not its chart meanwhile
  assert.equal(v.data, null);
  assert.equal(v.failed, false);  // "Loading…", not "couldn't load"
  v.take('t1|1y', false, null, 2000);
  v.ask('t1|30d');                // the failure was the other range's
  assert.equal(v.failed, false);
});

test('newestFetchMs: the latest fetch, else none; never after the read', () => {
  const readAt = 1_000_000_000;
  assert.equal(newestFetchMs({ a: { fetched_at: 900_000 }, b: { fetched_at: 950_000 }, c: {} }, readAt), 950_000_000);
  assert.equal(newestFetchMs({ typed: { fetched_at: 0 }, gone: undefined }, readAt), 0);
  assert.equal(newestFetchMs({}, readAt), 0);
  assert.equal(newestFetchMs({ ahead: { fetched_at: 1_000_060 } }, readAt), readAt);
});
