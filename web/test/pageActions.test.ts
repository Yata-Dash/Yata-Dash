// Run with `npm test` in web/.
// The actions main.ts registers (utils/actions.ts): the page's own controls in
// templates/index.html, and the components' actions that need its state.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const server = { configured: false };
const alice = { id: 't1', name: 'Alice', url: 'https://example.com', type: 'unit3d', enabled: true, supports_html_scrape: true };
const entry = { tracker_id: 't1', ok: true, fields: { ratio: { value: 2, source: 'api', updated_at: 1 } }, fetched_at: 1 };
const { document, sent } = openPage(r => {
  if (r.path === '/api/stats') return { body: { t1: entry } };
  if (r.path === '/api/stats/t1') return { body: entry };
  if (r.path === '/api/stats/t1/refresh') return { body: entry };
  if (r.path === '/api/trackers') return { body: [alice] };
  if (r.path === '/api/trackers/t1/logged-in') return { body: alice };
  if (r.path === '/api/scrape/t1') return { body: entry };
  if (r.path === '/api/scrape-status') return { body: { t1: { allowed: true } } };
  if (r.path === '/api/settings') return { body: { torrent_clients: [] } };
  if (r.path === '/api/auth/status') return { body: { configured: server.configured, authenticated: true, username: 'alice', min_password_len: 12 } };
  if (r.path === '/api/auth/logout') return { body: { ok: true } };
  if (r.path === '/api/auth/login') return { body: { ok: true } };
  if (r.path === '/api/tokens' && r.method === 'POST') return { body: { token: 'yata_0000', info: { id: 'k1', name: r.body.name, prefix: 'yata_0000…', created_at: 1, last_used_at: 0, access: r.body.access } } };
  if (r.path === '/api/tokens') return { body: [] };
  return undefined;
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
await import('../src/main.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));
const account = await import('../src/components/accountSettings.ts');

const click = (el: Element | null) => { assert.ok(el, 'the control is there'); el!.dispatchEvent(new MouseEvent('click', { bubbles: true })); };

test('the view buttons switch the dashboard between grid and table', async () => {
  const shown = (id: string) => document.getElementById(id)!.style.display !== 'none';
  click(document.querySelector('[data-click="setView"][data-id="table"]'));
  assert.ok(shown('view-table') && !shown('view-grid'));
  click(document.querySelector('[data-click="setView"][data-id="grid"]'));
  assert.ok(shown('view-grid') && !shown('view-table'));
});

test("the trackers table's headers sort it", async () => {
  await until(() => document.querySelector('#trk-tbody tr.trk-row') !== null, 'the trackers table');
  const th = () => document.querySelector('[data-click="trkSort"][data-id="name"]')!.closest('th')!;
  const before = th().getAttribute('aria-sort');
  click(document.querySelector('[data-click="trkSort"][data-id="name"]'));
  assert.notEqual(th().getAttribute('aria-sort'), before);
});

test('number fields keep inside their limits as they are typed', () => {
  const type = (id: string, value: string) => {
    const el = document.getElementById(id) as HTMLInputElement;
    el.value = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    return el.value;
  };
  assert.equal(type('s-backup-keep', '150'), '99');
  assert.equal(type('s-backup-keep', ''), '1');
  assert.equal(type('s-refresh-interval', '5'), '15');
  assert.equal(type('s-hnr-days', ''), '', 'an empty hit & run window means the default');
  assert.equal(type('s-hnr-days', '0'), '1');
});

test('Enter in the token name creates the token', async () => {
  await (await import('../src/components/tokensTab.ts')).loadApiTokens(); // as opening the Integrations tab does
  const name = document.getElementById('s-token-name') as HTMLInputElement;
  name.value = 'Widget';
  const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true });
  name.dispatchEvent(enter);
  assert.equal(enter.defaultPrevented, true);
  await until(() => sent.some(r => r.method === 'POST' && r.path === '/api/tokens'), 'the new token');
  assert.equal(sent.find(r => r.method === 'POST' && r.path === '/api/tokens')!.body.name, 'Widget');
});

test('Import config opens the file picker', () => {
  const input = document.getElementById('s-import-file') as HTMLInputElement;
  let opened = 0;
  input.click = () => { opened++; };
  click(document.querySelector('[data-click="pickFile"][data-id="s-import-file"]'));
  assert.equal(opened, 1);
});

test("the tracker panel's Details button opens that tracker's page", async () => {
  location.hash = '#/';
  click(document.querySelector('[data-click="openEditModal"][data-id="t1"]'));
  await until(() => (document.getElementById('modal-tracker-id') as HTMLInputElement).value === 't1', 'the panel');
  click(document.querySelector('[data-click="openDetailFromPanel"]'));
  await until(() => document.getElementById('view-detail')!.style.display === 'block', 'the Detail page');
  click(document.querySelector('[data-click="closeTrackerDetail"]'));
});

test("a column's switch in Customize columns shows or hides it", async () => {
  await until(() => document.querySelector('[data-click="openColCustomizer"]') !== null, 'the table');
  click(document.querySelector('[data-click="openColCustomizer"]'));
  const sw = () => document.querySelector<HTMLElement>('#col-modal [data-click="toggleColVisible"]:not([disabled])');
  await until(() => sw() !== null, 'the column list');
  const key = sw()!.dataset['id']!;
  const before = sw()!.getAttribute('aria-checked');
  click(sw());
  const after = document.querySelector(`#col-modal [data-click="toggleColVisible"][data-id="${key}"]`)!.getAttribute('aria-checked');
  assert.notEqual(after, before);
});

test("Detail's buttons refresh, record a login, and go back", async () => {
  const detail = () => document.getElementById('view-detail')!;
  click(document.querySelector('[data-click="setView"][data-id="grid"]'));
  await until(() => document.querySelector('[data-click="openTrackerDetail"][data-id="t1"]') !== null, 'the tracker name');
  click(document.querySelector('[data-click="openTrackerDetail"][data-id="t1"]'));
  await until(() => detail().querySelector('[data-click="closeTrackerDetail"]') !== null, 'the Detail page');
  const posts = () => sent.filter(r => r.method === 'POST').map(r => r.path);
  click(detail().querySelector('[data-click="refreshSingle"]'));
  await until(() => posts().includes('/api/stats/t1/refresh'), 'the refresh');
  click(detail().querySelector('[data-click="recordTrackerLogin"]:not([data-clear])'));
  await until(() => posts().includes('/api/trackers/t1/logged-in'), 'the recorded login');
  click(detail().querySelector('[data-click="closeTrackerDetail"]'));
  await until(() => detail().style.display === 'none', 'the page to close');
  assert.notEqual(document.getElementById('view-grid')!.style.display, 'none', 'Back shows the view it was opened from');
});

test("a Detail chart's button opens it in History", async () => {
  const detail = () => document.getElementById('view-detail')!;
  click(document.querySelector('[data-click="openTrackerDetail"][data-id="t1"]'));
  await until(() => detail().querySelector('.detail-chart-open') !== null, 'the charts');
  click(detail().querySelector('.detail-chart-open'));
  assert.equal(detail().style.display, 'none');
  assert.notEqual(document.getElementById('view-history')!.style.display, 'none', 'History is shown');
  click(document.querySelector('[data-click="setView"][data-id="grid"]'));
});

test("an expanded row's profile button scrapes that tracker", async () => {
  const row = () => document.getElementById('trow-t1')!;
  await until(() => document.getElementById('trow-t1') !== null, 'the table row');
  click(row().querySelector('td'));
  const btn = () => document.querySelector('#trow-exp-t1 [data-click="scrapeProfile"]');
  await until(() => btn() !== null, "the row's scrape button");
  click(btn());
  await until(() => sent.some(r => r.method === 'POST' && r.path === '/api/scrape/t1'), 'the scrape');
});

test("the login warning's checkbox saves the choice", async () => {
  server.configured = false;
  await account.renderAccountSection();
  const box = document.getElementById('s-login-warn') as HTMLInputElement;
  box.checked = false;
  box.dispatchEvent(new Event('change', { bubbles: true }));
  await until(() => sent.some(r => r.method === 'PATCH' && r.path === '/api/settings'), 'the save');
  assert.deepEqual(sent.find(r => r.method === 'PATCH')!.body, { hide_login_warning: true });
});

test('Log out signs out and shows the sign-in form', async () => {
  server.configured = true;
  await account.renderAccountSection();
  assert.equal(document.getElementById('login-overlay')!.style.display, 'none');
  click(document.querySelector('[data-click="doLogout"]'));
  await until(() => sent.some(r => r.path === '/api/auth/logout'), 'the logout request');
  await until(() => document.getElementById('login-overlay')!.style.display === 'flex', 'the sign-in form');
});

test('the sign-in form signs in', async () => {
  (document.getElementById('login-username') as HTMLInputElement).value = 'alice';
  (document.getElementById('login-password') as HTMLInputElement).value = 'correct horse battery staple';
  const submit = new Event('submit', { bubbles: true, cancelable: true });
  document.getElementById('login-form')!.dispatchEvent(submit);
  assert.equal(submit.defaultPrevented, true, 'the page does not navigate');
  await until(() => sent.some(r => r.path === '/api/auth/login'), 'the sign-in request');
  const body = sent.find(r => r.path === '/api/auth/login')!.body;
  assert.deepEqual([body.username, body.password], ['alice', 'correct horse battery staple']);
});

test('Escape closes the update dialog, and not the form under it', async () => {
  const { openUpdateDialog } = await import('../src/components/updateDialog.ts');
  const formShown = () => document.getElementById('tracker-panel')!.style.display !== 'none';
  const dialogOpen = () => document.getElementById('update-modal')!.classList.contains('open');
  const escape = () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  await until(() => document.querySelector('[data-click="openEditModal"][data-id="t1"]') !== null, 'the Edit button');
  click(document.querySelector('[data-click="openEditModal"][data-id="t1"]'));
  await until(formShown, 'the form');
  await openUpdateDialog();
  assert.ok(dialogOpen());
  escape();
  assert.deepEqual([dialogOpen(), formShown()], [false, true]);
  escape();
  assert.equal(formShown(), false);
});
