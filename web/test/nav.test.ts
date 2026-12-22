// Run with `npm test` in web/.
// The page's addresses (utils/nav.ts): the browser's Back and Forward move
// between Yata's pages, a link opens the page it names, and Dashboard is Grid
// or Detail. The page is opened on a tracker's address, signed out.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const server = { authenticated: false };
const deleting = { done: () => {} };
let trackers = [
  { id: 't1', name: 'Alice', url: 'https://example.com', type: 'unit3d', enabled: true },
  { id: 'b/2', name: 'Bob', url: 'https://bob.example.com', type: 'unit3d', enabled: true },
  { id: 't3', name: 'Carol', url: 'https://carol.example.com', type: 'unit3d', enabled: true },
];
const { document } = openPage(r => {
  if (r.path === '/api/auth/status') return { body: { configured: true, authenticated: server.authenticated, username: 'alice', min_password_len: 12 } };
  if (r.path === '/api/auth/login') { server.authenticated = true; return { body: { ok: true } }; }
  if (!server.authenticated) return { status: 401 };
  if (r.path === '/api/trackers') return { body: trackers };
  if (r.path === '/api/trackers/t3' && r.method === 'DELETE') {
    return new Promise(done => { deleting.done = () => { trackers = trackers.filter(t => t.id !== 't3'); done({ body: { ok: true } }); }; });
  }
  if (r.path === '/api/stats') return { body: {} };
  if (r.path === '/api/settings') return { body: { torrent_clients: [] } };
  if (r.path === '/api/scrape-status') return { body: {} };
  return undefined; // no route data either: Pathways is off
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
// Browsers go back a moment later; happy-dom does it at once.
const goBack = history.back.bind(history);
history.back = () => { setTimeout(goBack, 5); };
location.hash = '#/tracker/t1';
await import('../src/main.ts');
const nav = await import('../src/utils/nav.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));

const PAGES = ['view-grid', 'view-table', 'view-history', 'view-pathways', 'view-detail', 'settings-page'];
const shown = () => PAGES.filter(id => document.getElementById(id)!.style.display !== 'none').join();
const click = (sel: string) => {
  const el = document.querySelector(sel);
  assert.ok(el, `${sel} is there`);
  el!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
};
const at = (address: string) => until(() => location.hash === address, `${address}, not ${location.hash}`);
const back = (address: string) => { history.back(); return at(address); };
const formOpen = () => document.getElementById('tracker-panel')!.style.display !== 'none';
const nameField = () => document.getElementById('modal-name') as HTMLInputElement;

test('a page opened by its address is there after signing in', async () => {
  await until(() => document.getElementById('login-overlay')!.style.display === 'flex', 'the sign-in form');
  document.getElementById('login-form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await until(() => /Alice/.test(document.querySelector('.detail-title')?.textContent ?? ''), "Alice's page");
  assert.equal(shown(), 'view-detail');
});

test('its Back button stays in Yata when nothing came before it', () => {
  const entries = history.length;
  click('[data-click="closeTrackerDetail"]');
  assert.deepEqual([location.hash, shown(), history.length], ['#/grid', 'view-grid', entries]);
});

test('Back and Forward go through the views', async () => {
  click('[data-click="setView"][data-id="table"]');
  click('[data-click="setView"][data-id="history"]');
  assert.deepEqual([location.hash, shown()], ['#/history', 'view-history']);
  await back('#/detail');
  assert.equal(shown(), 'view-table');
  assert.deepEqual([...document.querySelectorAll('.view-btn.active')].map(b => b.id), ['btn-table-view']);
  history.forward();
  await at('#/history');
  assert.equal(shown(), 'view-history');
});

test('Dashboard goes to Grid or Detail, whichever was used last', () => {
  click('.topbar-badge');
  assert.deepEqual([location.hash, shown()], ['#/detail', 'view-table']);
  const entries = history.length;
  click('.topbar-badge');
  assert.equal(history.length, entries, 'already there: nothing for Back to repeat');
  click('[data-click="setView"][data-id="grid"]');
  click('[data-click="setView"][data-id="history"]');
  click('.topbar-logo');
  assert.deepEqual([location.hash, shown()], ['#/grid', 'view-grid']);
  click('#settings-btn');
  click('.settings-back');
  assert.deepEqual([location.hash, shown()], ['#/grid', 'view-grid']);
});

test("Back from a tracker's page, by either button, is the page it was opened from", async () => {
  click('[data-click="setView"][data-id="table"]');
  click('#view-table [data-click="openTrackerDetail"][data-id="b/2"]');
  assert.deepEqual([location.hash, shown()], ['#/tracker/b%2F2', 'view-detail']);
  assert.match(document.querySelector('.detail-title')!.textContent!, /Bob/);
  await back('#/detail');
  assert.equal(shown(), 'view-table');
  click('#view-table [data-click="openTrackerDetail"][data-id="t1"]');
  click('[data-click="closeTrackerDetail"]');
  click('[data-click="closeTrackerDetail"]'); // a double click
  await at('#/detail');
  await new Promise(r => setTimeout(r, 30));
  assert.equal(location.hash, '#/detail', 'a double click goes back once');
});

test('each Settings tab has an address, and Settings opens on the last one', async () => {
  click('#settings-btn');
  assert.equal(location.hash, '#/settings/general');
  click('.settings-tab[data-tab="qui"]');
  assert.equal(location.hash, '#/settings/integrations');
  await back('#/settings/general');
  assert.equal(document.querySelector<HTMLElement>('.settings-tab.active')!.dataset['tab'], 'general');
  click('.settings-tab[data-tab="display"]');
  click('.topbar-badge');
  click('#settings-btn');
  assert.deepEqual([location.hash, shown()], ['#/settings/display', 'settings-page']);
});

test("Back closes a tracker's form; Cancel leaves none to go back to", async () => {
  click('.settings-tab[data-tab="trackers"]');
  click('#trk-tbody [data-click="openEditModal"][data-id="t1"]');
  assert.deepEqual([location.hash, formOpen(), nameField().value], ['#/settings/trackers/t1', true, 'Alice']);
  await back('#/settings/trackers');
  assert.equal(formOpen(), false);
  click('#trk-tbody [data-click="openEditModal"][data-id="t1"]');
  click('[data-click="closeModal"]');
  await at('#/settings/trackers');
  assert.equal(formOpen(), false);
  await back('#/settings/display');
});

test('a form left for another tab keeps what was typed, and Edit starts afresh', () => {
  click('[data-click="setView"][data-id="grid"]');
  click('#view-grid [data-click="openEditModal"][data-id="t1"]');
  nameField().value = 'Typed';
  click('.settings-tab[data-tab="display"]');
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); // for whatever is on this tab
  click('.settings-tab[data-tab="trackers"]');
  assert.deepEqual([location.hash, formOpen(), nameField().value], ['#/settings/trackers/t1', true, 'Typed']);
  click('[data-click="setView"][data-id="grid"]');
  click('#view-grid [data-click="openEditModal"][data-id="t1"]');
  assert.equal(nameField().value, 'Alice');
});

test('Cancel in a form opened from the dashboard shows the list, in its place', async () => {
  const entries = history.length;
  click('[data-click="closeModal"]');
  assert.deepEqual([location.hash, formOpen(), history.length], ['#/settings/trackers', false, entries]);
  await back('#/grid');
});

test('a delete that finishes late leaves the form opened since alone', async () => {
  click('#view-grid [data-click="openEditModal"][data-id="t3"]');
  click('[data-click="showDeleteConfirm"]');
  click('[data-click="confirmDeletePopup"]');
  await back('#/grid');
  click('#view-grid [data-click="openEditModal"][data-id="t1"]');
  nameField().value = 'Typed';
  deleting.done();
  await until(() => document.getElementById('card-t3') === null, "Carol's card gone");
  assert.deepEqual([location.hash, formOpen(), nameField().value], ['#/settings/trackers/t1', true, 'Typed']);
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  assert.deepEqual([location.hash, formOpen()], ['#/settings/trackers', false]);
  await back('#/grid');
});

test('an open dialog closes with its page', async () => {
  click('[data-click="setView"][data-id="table"]');
  const dialog = document.getElementById('col-modal')!;
  click('[data-click="openColCustomizer"]');
  assert.ok(dialog.classList.contains('open'));
  await back('#/grid');
  assert.equal(dialog.classList.contains('open'), false);
});

test('an address with nothing behind it opens the nearest page', async () => {
  for (const [asked, given] of [
    ['#/nonsense', '#/grid'],
    ['#/pathways', '#/grid'], // off
    ['#/settings/nonsense', '#/settings/trackers'], // the tab last open
    ['#/settings/trackers/gone', '#/settings/trackers'],
    ['#/tracker/%zz', '#/grid'],
  ]) {
    click('[data-click="setView"][data-id="history"]');
    location.hash = asked;
    window.dispatchEvent(new Event('hashchange'));
    await at(given);
  }
  location.hash = '#/tracker/gone';
  window.dispatchEvent(new Event('hashchange'));
  assert.match(document.getElementById('view-detail')!.textContent!, /Tracker not found/);
  click('#view-detail a[href="#/"]');
  assert.equal(shown(), 'view-grid');
});

test('an address names its page, and no address is where the user left off', () => {
  for (const address of ['#/grid', '#/detail', '#/history', '#/pathways', '#/tracker/b%2F2',
    '#/settings/data-sources', '#/settings/trackers', '#/settings/trackers/new', '#/settings/trackers/b%2F2']) {
    assert.equal(nav.addressOf(nav.parseRoute(address)), address);
  }
  assert.equal(nav.parseRoute('').page, 'start');
  assert.equal(nav.parseRoute('#/').page, 'dashboard');
});
