// Stats answers that arrive out of order. Each request can be held open and
// answered when the test says, to replay the orders that went wrong: a Refresh
// pressed while the page loads, a read landing after a Retry, and a Retry
// whose answer is lost.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';
import type { Reply, Sent } from './page.ts';

type Held = { answered: Promise<Reply>; answer: (r: Reply) => void };
const held: Record<string, Held[]> = {};
/** Holds the next request to `${method} ${path}` until answer() is called. */
function hold(route: string): Held {
  let answer!: (r: Reply) => void;
  const h = { answered: new Promise<Reply>(res => { answer = res; }), answer: (r: Reply) => answer(r) };
  (held[route] ??= []).push(h);
  return h;
}

const entry = (ratio: number) =>
  ({ tracker_id: 't1', ok: true, fields: { ratio: { value: ratio, source: 'api', updated_at: 1 } }, fetched_at: 1 });
let stored: unknown = { t1: entry(1) };

const settings = hold('GET /api/settings');
const { document, sent } = openPage((r: Sent) => {
  const h = held[`${r.method} ${r.path}`]?.shift();
  if (h) return h.answered;
  if (r.path === '/api/trackers') return { body: [{ id: 't1', name: 'Alice', url: 'https://example.com', type: 'unit3d', enabled: true }] };
  if (r.path === '/api/settings') return { body: { torrent_clients: [] } };
  if (r.path === '/api/auth/status') return { body: { configured: false, authenticated: true } };
  if (r.path === '/api/stats') return { body: stored };
  return undefined;
});

// The page's timers would keep this process alive; the minute read is run by hand.
const timers: { fn: () => void; ms?: number }[] = [];
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => {
  timers.push({ fn, ms });
  return realSetInterval(fn, ms).unref();
}) as unknown as typeof setInterval;
const state = await import('../src/state.ts');
await import('../src/main.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));

const count = (route: string) => sent.filter(r => `${r.method} ${r.path}` === route).length;
const ratio = () => state.statsCache['t1']?.fields?.['ratio']?.value;
/** Runs the newest minute read, as its timer would. */
const minuteRead = () => timers.filter(t => t.ms === 60_000).at(-1)!.fn();
const tick = () => new Promise(r => setTimeout(r, 20));
/** Presses Retry for a tracker, through the action its buttons name. */
function retry(id: string): void {
  const btn = document.createElement('button');
  btn.dataset['click'] = 'refreshSingle';
  btn.dataset['id'] = id;
  document.body.appendChild(btn);
  btn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  btn.remove();
}

test('a Refresh pressed while the page loads still releases its spinner', async () => {
  await until(() => count('GET /api/settings') === 1, 'the page asking for its settings');
  const refresh = hold('POST /api/stats/refresh');
  document.getElementById('refresh-btn')!.dispatchEvent(new Event('click'));
  await until(() => count('POST /api/stats/refresh') === 1, 'the Refresh request');
  settings.answer({ body: {} });
  await until(() => count('GET /api/scrape-status') >= 1, 'the page finishing its load');
  refresh.answer({ body: { t1: entry(2) } });
  const btn = document.getElementById('refresh-btn') as HTMLButtonElement;
  await until(() => !btn.disabled && !document.getElementById('refresh-icon')!.classList.contains('spinning'),
    'the spinner released');
  await until(() => ratio() === 2, "the Refresh's numbers shown");
});

test("a read that lands after a Retry doesn't put back older numbers", async () => {
  await until(() => count('GET /api/scrape-status') >= 2, "the Refresh's cycle finishing");
  await tick();
  const answer = hold('POST /api/stats/t1/refresh');
  retry('t1');
  await until(() => count('POST /api/stats/t1/refresh') === 1, 'the Retry request');
  const read = hold('GET /api/stats');
  const reads = count('GET /api/stats');
  minuteRead();
  await until(() => count('GET /api/stats') === reads + 1, 'the minute read');
  answer.answer({ body: entry(3) });
  await until(() => ratio() === 3, "the Retry's numbers shown");
  read.answer({ body: { t1: entry(1) } });
  await tick();
  assert.equal(ratio(), 3);
});

test("a read that skipped a tracker for a Retry whose answer was lost doesn't hide it from the next read", async () => {
  const before = ratio();
  const read = hold('GET /api/stats');
  const reads = count('GET /api/stats');
  minuteRead();
  await until(() => count('GET /api/stats') === reads + 1, 'the minute read');
  const answer = hold('POST /api/stats/t1/refresh');
  retry('t1');
  await until(() => count('POST /api/stats/t1/refresh') === 2, 'the Retry request');
  read.answer({ body: { t1: entry(4) } });
  await tick();
  answer.answer({ status: 500, body: { error: 'lost' } });
  await tick();
  assert.equal(ratio(), before, 'the skipped entry is not applied yet');
  stored = { t1: entry(4) };
  minuteRead();
  await until(() => ratio() === 4, 'the next read applying it');
});

const loading = () => document.getElementById('card-t1')!.classList.contains('loading');

test('of two Retries on one tracker, the later one wins however they are answered', async () => {
  const sentBefore = count('POST /api/stats/t1/refresh');
  const first = hold('POST /api/stats/t1/refresh');
  retry('t1');
  const second = hold('POST /api/stats/t1/refresh');
  retry('t1');
  await until(() => count('POST /api/stats/t1/refresh') === sentBefore + 2, 'both Retry requests');
  second.answer({ body: entry(6) });
  await until(() => ratio() === 6, "the second Retry's numbers shown");
  await tick();
  assert.ok(loading(), 'still loading while the first Retry is unanswered');
  first.answer({ body: entry(5) });
  await until(() => !loading(), 'the card done loading');
  assert.equal(ratio(), 6, "the first Retry's older answer is dropped");
});

test('a Retry still counts when the one after it fails', async () => {
  const sentBefore = count('POST /api/stats/t1/refresh');
  const first = hold('POST /api/stats/t1/refresh');
  retry('t1');
  const second = hold('POST /api/stats/t1/refresh');
  retry('t1');
  await until(() => count('POST /api/stats/t1/refresh') === sentBefore + 2, 'both Retry requests');
  second.answer({ status: 500, body: { error: 'lost' } });
  await tick();
  first.answer({ body: entry(7) });
  await until(() => ratio() === 7 && !loading(), "the first Retry's numbers shown");
});

test('a read that repaints the page leaves a tracker being retried loading', async () => {
  const answer = hold('POST /api/stats/t1/refresh');
  retry('t1');
  await until(loading, 'the card loading');
  stored = { t1: entry(8) };
  const reads = count('GET /api/stats');
  minuteRead();
  await until(() => count('GET /api/stats') === reads + 1, 'the minute read');
  await tick();
  assert.ok(loading(), 'still loading');
  answer.answer({ body: entry(9) });
  await until(() => ratio() === 9 && !loading(), "the Retry's numbers shown");
});
