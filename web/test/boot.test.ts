// Run with `npm test` in web/.
// A page that is refreshed has everything the same page has when it is opened
// inside the app, however late the ranks arrive; and a change of definitions
// reaches the page on screen.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const rank = (name: string, color: string) => ({ name, order: name === 'User' ? 1 : 2, style: { color }, requirements: { min_ratio: 1 }, perks: [] });
let ranks = [rank('User', '#112233'), rank('Elite', '#445566')];
const alice = {
  id: 't1', name: 'Alice', url: 'https://example.com', type: 'unit3d', def_key: 'madeup', enabled: true,
  targets: { ratio: '1' }, target_group: 'Elite',
};
const { document, sent } = openPage(async r => {
  if (r.path === '/api/tracker-groups') {
    await new Promise(done => setTimeout(done, 80)); // after everything else
    return { body: { madeup: ranks } };
  }
  if (r.path === '/api/stats') return { body: { t1: { tracker_id: 't1', ok: true, fetched_at: 1, fields: { group: { value: 'User', source: 'api' } } } } };
  if (r.path === '/api/trackers') return { body: [alice] };
  if (r.path === '/api/trackers/t1') return { body: alice };
  if (r.path === '/api/settings') return { body: { torrent_clients: [], group_name_style: 'styled' } };
  if (r.path === '/api/auth/status') return { body: { configured: false, authenticated: true } };
  if (r.path === '/api/scrape-status') return { body: {} };
  if (r.path === '/api/defs') return { body: { trackers: [], types: [], issues: [] } };
  if (r.path === '/api/defs/reload') return { body: { ok: true, trackers: 1, types: 1, issues: [] } };
  if (r.path === '/api/pathways/targets') return { body: { targets: [], source: {} } };
  if (r.path.startsWith('/api/history')) return { body: { range: { from: 0, to: 1, granularity: 'daily' }, series: [], events: [], outages: [] } };
  return undefined;
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
location.hash = '#/settings/trackers/t1';
await import('../src/main.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));
const asked = (path: string) => sent.filter(r => r.path === path).length;

test("a tracker's form has its target rank after a refresh", async () => {
  const name = () => document.getElementById('modal-name') as HTMLInputElement;
  await until(() => name().value === 'Alice', 'the form');
  assert.notEqual(document.getElementById('modal-target-group-row')!.style.display, 'none');
  assert.match(document.getElementById('modal-target-group-hint')!.textContent!, /Elite/);
});

test('changed definitions reach the page on screen, and Pathways', async () => {
  location.hash = '#/tracker/t1';
  window.dispatchEvent(new Event('hashchange'));
  const page = () => document.getElementById('view-detail')!.innerHTML;
  await until(() => page().includes('#112233') && page().includes('Progression coach'), "the tracker's page");
  const before = asked('/api/pathways/targets');
  ranks = [rank('User', '#778899'), rank('Elite', '#445566')];
  document.querySelector('[data-click="reloadDefs"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  await until(() => page().includes('#778899'), 'the new colour');
  assert.ok(asked('/api/pathways/targets') > before, 'the pathways are read again');
});
