// Run with `npm test` in web/.
// Where the page goes after a tracker is added: the first one to the dashboard,
// the others to the list they were added from.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const def = (key: string, name: string) =>
  ({ key, name, abbr: key.toUpperCase(), type: 'unit3d', url: `https://${key}.invalid`, approval_status: 'approved' });
let trackers: { id: string; name: string }[] = [];
/** Holds back the list of trackers, as a slow connection would. */
let gate: Promise<void> | null = null;
const { document, sent } = openPage(async r => {
  if (r.path === '/api/auth/status') return { body: { configured: false, authenticated: true } };
  if (r.path === '/api/defs') return { body: { types: [{ key: 'unit3d', label: 'UNIT3D' }], issues: [], trackers: [def('ald', 'Alder'), def('bir', 'Birch')] } };
  if (r.path === '/api/trackers' && r.method === 'POST') {
    const t = { type: 'unit3d', enabled: true, ...r.body, id: `t${sent.length}` };
    trackers = [...trackers, t];
    return { body: t };
  }
  if (r.path === '/api/trackers') { await gate; return { body: trackers }; }
  if (r.path === '/api/settings') return { body: { torrent_clients: [] } };
  if (r.path === '/api/stats' || r.path === '/api/scrape-status') return { body: {} };
  return undefined;
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
// Browsers go back a moment later; happy-dom does it at once.
const goBack = history.back.bind(history);
history.back = () => { setTimeout(goBack, 5); };
await import('../src/main.ts');
const nav = await import('../src/utils/nav.ts');
const state = await import('../src/state.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));

const $ = <T extends HTMLElement = HTMLInputElement>(id: string) => document.getElementById(id) as T;
const grid = () => $('tracker-grid').textContent ?? '';
const at = (address: string) => until(() => location.hash === address, `${address}, not ${location.hash}`);
const click = (sel: string) => {
  const el = document.querySelector(sel);
  assert.ok(el, `${sel} is there`);
  el!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
};
const LIST = '#/settings/trackers';
const FORM = `${LIST}/new`;
async function save(name: string) {
  await at(FORM);
  await until(() => $<HTMLSelectElement>('modal-add-select').options.length > 1, 'the trackers to choose from');
  $('modal-add-search').value = name;
  $('modal-add-search').dispatchEvent(new Event('input', { bubbles: true }));
  assert.equal($('modal-name').value, name);
  click('#modal-save-btn');
}

test('the first tracker, added from the welcome, leads to its card', async () => {
  await until(() => /Welcome to Yata/.test(grid()), 'the welcome');
  let open = () => {};
  gate = new Promise(done => { open = done; });
  click('[data-focus-key="add-first"]');
  await save('Alder');
  await until(() => trackers.length === 1, 'the tracker is added');
  await new Promise(r => setTimeout(r, 30));
  assert.equal(location.hash, FORM, 'not yet: the dashboard would show the welcome again');
  click('#modal-save-btn');
  gate = null;
  open();
  await at('#/grid');
  assert.match(grid(), /Alder/);
  assert.equal(trackers.length, 1, 'a second click while it loads adds nothing');
});

test('the next one leads back to the list', async () => {
  nav.go({ page: 'settings', tab: 'trackers', form: '' });
  nav.go({ page: 'settings', tab: 'trackers', form: nav.NEW_TRACKER });
  await save('Birch');
  await at(LIST);
  assert.equal(trackers.length, 2);
});

test('the first one added from Settings leads to the dashboard, and Back to the list', async () => {
  trackers = [];
  state.setTrackers([]);
  nav.go({ page: 'settings', tab: 'trackers', form: nav.NEW_TRACKER });
  await save('Birch');
  await at('#/grid');
  assert.match(grid(), /Birch/);
  history.back();
  await at(LIST);
});
