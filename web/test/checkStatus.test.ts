// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { notStored, testRank, testToast } from '../src/utils/checkStatus.ts';

const ok = { status: 'ok' };
const unstored = { status: 'ok', detail: 'store_error' };
const res = (api: object, scrape: object) => ({ api, scrape, tested_at: 0 }) as Parameters<typeof testRank>[0];

test('a check that worked but wasn’t stored is told apart from plain ok', () => {
  assert.equal(notStored(unstored), true);
  assert.equal(notStored(ok), false);
  assert.equal(notStored({ status: 'fail', detail: 'store_error' }), false);
});

test('a result that wasn’t stored sorts with the problems, not the healthy', () => {
  const healthy = testRank(res(ok, ok));
  const notSetUp = testRank(res(ok, { status: 'not_configured' }));
  const nothingKnown = testRank(undefined);
  const r = testRank(res(unstored, ok));
  assert.ok(r < healthy && r < nothingKnown, `rank ${r}`);
  assert.equal(r, notSetUp);
  assert.ok(testRank(res(ok, { status: 'fail' })) < r, 'a failure still comes first');
});

test('the Test toast warns when a result wasn’t stored', () => {
  assert.deepEqual(testToast(res(unstored, ok)), { text: 'API ok, not stored, scrape ok', type: 'warning' });
  assert.deepEqual(testToast(res(ok, ok)), { text: 'API ok, scrape ok', type: 'success' });
  assert.equal(testToast(res(unstored, { status: 'fail' })).type, 'error');
});
