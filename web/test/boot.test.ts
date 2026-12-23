// Run with `npm test` in web/.
// A page that is refreshed has everything the same page has when it is opened
// inside the app, however late the ranks arrive; and a change of definitions
// reaches the page on screen.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const rank = (name: string, color: string) => ({ name, order: name === 'User' ? 1 : 2, style: { color }, requirements: { min_ratio: 1 }, perks: [] });
let targets: { name: string }[] | null = [{ name: 'Bob' }];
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
  if (r.path === '/api/pathways/targets') return targets ? { body: { targets, source: {} } } : { status: 500 };
  if (r.path.startsWith('/api/pathways/paths')) return { body: { target: 'Bob', paths: [], suggestions: [], source: {} } };
  if (r.path.startsWith('/api/history')) return { body: { range: { from: 0, to: 1, granularity: 'daily' }, series: [], events: [], outages: [] } };
  return undefined;
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
location.hash = '#/settings/trackers/t1';
localStorage.setItem('u3d-pathway-target', 'Bob');
await import('../src/main.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));
const reload = async () => {
  const before = asked('/api/pathways/targets');
  document.querySelector('[data-click="reloadDefs"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  await until(() => asked('/api/pathways/targets') > before, 'the pathways read again');
  await new Promise(done => setTimeout(done, 20)); // and drawn
};
const asked = (path: string) => sent.filter(r => r.path === path).length;

test("a tracker's form has its target rank after a refresh", async () => {
  const name = () => document.getElementById('modal-name') as HTMLInputElement;
  await until(() => name().value === 'Alice', 'the form');
  assert.notEqual(document.getElementById('modal-target-group-row')!.style.display, 'none');
  assert.match(document.getElementById('modal-target-group-hint')!.textContent!, /Elite/);
});

test('changed definitions reach the page on screen', async () => {
  location.hash = '#/tracker/t1';
  window.dispatchEvent(new Event('hashchange'));
  const page = () => document.getElementById('view-detail')!.innerHTML;
  await until(() => page().includes('#112233') && page().includes('Progression coach'), "the tracker's page");
  ranks = [rank('User', '#778899'), rank('Elite', '#445566')];
  await reload();
  assert.match(page(), /#778899/);
});

test('changed definitions reach Pathways, which a failed read leaves as it was', async () => {
  location.hash = '#/pathways';
  window.dispatchEvent(new Event('hashchange'));
  const routes = () => document.getElementById('pw-body')!.textContent!;
  await until(() => routes().includes('into Bob'), "Bob's routes");
  targets = null;
  await reload();
  assert.equal(location.hash, '#/pathways');
  assert.match(routes(), /into Bob/);
  targets = [{ name: 'Carol' }];
  await reload();
  assert.equal(location.hash, '#/pathways');
  assert.doesNotMatch(routes(), /Bob/);
  assert.equal((document.getElementById('pw-target-input') as HTMLInputElement).value, '');
});
