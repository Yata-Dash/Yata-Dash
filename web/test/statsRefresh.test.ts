// The page reads the stored stats and contacts trackers only when asked: the
// first read and the timers GET /api/stats, and only the Refresh button (or
// an import, or a Retry) POSTs a refresh.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

// Yata's loop last fetched five minutes ago; a refresh fetches now.
const now = () => Math.floor(Date.now() / 1000);
const entry = (fetchedAt: number) =>
  ({ tracker_id: 't1', ok: true, fields: { ratio: { value: 2, source: 'api', updated_at: fetchedAt } }, fetched_at: fetchedAt });
let contacted = true;
let down = false;
const { document, sent } = openPage(r => {
  if (r.path === '/api/stats') return { body: { t1: entry(now() - 300), t2: { tracker_id: 't2', ok: false, error_kind: 'http_500', fields: {}, fetched_at: now() - 300 } } };
  if (down) return { status: 502 };
  if (r.path === '/api/stats/refresh' && r.method === 'POST') return { body: { t1: entry(contacted ? now() : 0) } };
  if (r.path === '/api/stats/t1/refresh' && r.method === 'POST') return { body: entry(now()) };
  if (r.path === '/api/stats/t2/refresh' && r.method === 'POST') return { body: { ...entry(now()), tracker_id: 't2' } };
  if (r.path === '/api/trackers') return { body: [
    { id: 't1', name: 'Alice', url: 'https://example.com', type: 'unit3d', enabled: true },
    { id: 't2', name: 'Bob', url: 'https://bob.example.com', type: 'unit3d', enabled: true },
    { id: 't3', name: 'Carol', url: '', type: '', enabled: false, targets: null, opted_out: true },
  ] };
  if (r.path === '/api/settings') return { body: { torrent_clients: [] } };
  if (r.path === '/api/auth/status') return { body: { configured: false, authenticated: true } };
  return undefined;
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
await import('../src/main.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));

test('the first read is a GET of the stored stats', async () => {
  await until(() => sent.some(r => r.path.startsWith('/api/stats')), 'a stats request');
  const first = sent.find(r => r.path.startsWith('/api/stats'))!;
  assert.deepEqual([first.method, first.path], ['GET', '/api/stats']);
});

test('an opted-out tracker is only a row in Settings → Trackers', async () => {
  await until(() => document.getElementById('card-t1') !== null && document.getElementById('trk-row-t1') !== null, 'the trackers');
  assert.ok(document.getElementById('trk-row-t3'), 'its row');
  assert.equal(document.getElementById('card-t3'), null);
  assert.equal(document.getElementById('trow-t3'), null);
  assert.doesNotMatch(document.getElementById('grid-filters')?.textContent ?? '', /Disabled/);
});

test('Settings → Trackers keeps to the order the cards were dragged into', async () => {
  localStorage.setItem('u3d-order', JSON.stringify(['t2', 't1']));
  location.hash = '#/settings/trackers';
  window.dispatchEvent(new Event('hashchange'));
  const order = () => [...document.querySelectorAll('#trk-tbody tr')].map(r => r.id).join();
  await until(() => order() === 'trk-row-t2,trk-row-t1,trk-row-t3', 'the dragged order');
  localStorage.removeItem('u3d-order');
  location.hash = '#/';
  window.dispatchEvent(new Event('hashchange'));
});

test('"Updated" says when Yata last fetched, not when the page read it', async () => {
  await until(() => document.getElementById('last-refresh')?.textContent === 'Updated 5m ago', 'the stamp');
});

test('the Refresh button asks Yata to contact the trackers', async () => {
  await until(() => !(document.getElementById('refresh-btn') as HTMLButtonElement).disabled, 'the button enabled');
  const before = sent.length;
  document.getElementById('refresh-btn')!.dispatchEvent(new Event('click'));
  await until(() => sent.slice(before).some(r => r.path === '/api/stats/refresh'), 'a refresh request');
  const r = sent.slice(before).find(r => r.path === '/api/stats/refresh')!;
  assert.equal(r.method, 'POST');
  assert.ok(!sent.slice(before).some(r => r.path.includes('force')), 'no ?force left');
});

// The stamp says so too, but narrow windows and phones don't show it.
test('the Refresh button shows that Yata could not be reached, until it answers again', async () => {
  const btn = document.getElementById('refresh-btn') as HTMLButtonElement;
  const press = async (failed: boolean) => {
    await until(() => !btn.disabled, 'the button enabled');
    btn.dispatchEvent(new Event('click'));
    await until(() => btn.classList.contains('refresh-failed') === failed, failed ? 'the failure shown' : 'the failure gone');
  };
  down = true;
  await press(true);
  assert.match(btn.title, /^Refresh all\nCould not reach Yata: ./);
  down = false;
  await press(false);
  assert.equal(btn.title, 'Refresh all');
});

test("a failed card's Retry button asks Yata to contact that tracker", async () => {
  const retry = () => document.querySelector<HTMLElement>('#card-t2 [data-click="refreshSingle"], [data-click="refreshSingle"][data-id="t2"]');
  await until(() => retry() !== null, "the failed card's Retry button");
  const before = sent.length;
  retry()!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  await until(() => sent.slice(before).some(r => r.path === '/api/stats/t2/refresh'), 'the Retry request');
  assert.deepEqual(sent.slice(before).filter(r => r.path.startsWith('/api/stats')).map(r => `${r.method} ${r.path}`),
    ['POST /api/stats/t2/refresh']);
});

test('a table row expands on a click, and its name opens Detail without collapsing it', async () => {
  const state = await import('../src/state.ts');
  const row = () => document.getElementById('trow-t1');
  await until(() => row() !== null, 'the table row');
  row()!.querySelector('td')!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  assert.ok(state.expandedRows.has('t1'), 'the row expands');
  row()!.querySelector('[data-click="openTrackerDetail"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  assert.ok(state.expandedRows.has('t1'), 'the name click did not reach the row');
  assert.notEqual(document.getElementById('view-detail')?.style.display, 'none', 'Detail is showing');
});

test("with no tracker ever contacted, nothing is said to be updated", async () => {
  contacted = false;
  const btn = document.getElementById('refresh-btn') as HTMLButtonElement;
  await until(() => !btn.disabled, 'the button enabled');
  const before = sent.length;
  btn.dispatchEvent(new Event('click'));
  await until(() => sent.slice(before).some(r => r.path === '/api/stats/refresh') && !btn.disabled, 'the Refresh answered');
  const stamp = document.getElementById('last-refresh')!;
  assert.deepEqual([stamp.textContent, stamp.title], ['', '']);
});
