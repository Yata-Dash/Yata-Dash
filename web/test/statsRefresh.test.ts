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
const { document, sent } = openPage(r => {
  if (r.path === '/api/stats') return { body: { t1: entry(now() - 300) } };
  if (r.path === '/api/stats/refresh' && r.method === 'POST') return { body: { t1: entry(now()) } };
  if (r.path === '/api/stats/t1/refresh' && r.method === 'POST') return { body: entry(now()) };
  if (r.path === '/api/trackers') return { body: [{ id: 't1', name: 'Alice', url: 'https://example.com', type: 'unit3d', enabled: true }] };
  if (r.path === '/api/settings') return { body: {} };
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

test('a Retry asks Yata to contact that tracker', async () => {
  const before = sent.length;
  await (window as any).refreshSingle('t1');
  assert.deepEqual(sent.slice(before).filter(r => r.path.startsWith('/api/stats')).map(r => `${r.method} ${r.path}`),
    ['POST /api/stats/t1/refresh']);
});
