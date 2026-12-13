// Run with `npm test` in web/.
// The actions main.ts registers, because they need the page's shared state
// (utils/actions.ts): the column switches, Detail's and a profile's buttons,
// and logging out and the login warning in Settings → Account.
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
  if (r.path === '/api/settings') return { body: {} };
  if (r.path === '/api/auth/status') return { body: { configured: server.configured, authenticated: true, username: 'alice', min_password_len: 12 } };
  if (r.path === '/api/auth/logout') return { body: { ok: true } };
  return undefined;
});
// The page's timers would keep this process alive after the tests.
const realSetInterval = globalThis.setInterval;
globalThis.setInterval = ((fn: () => void, ms?: number) => realSetInterval(fn, ms).unref()) as unknown as typeof setInterval;
await import('../src/main.ts');
document.dispatchEvent(new Event('DOMContentLoaded', { bubbles: true }));
const account = await import('../src/components/accountSettings.ts');

const click = (el: Element | null) => { assert.ok(el, 'the control is there'); el!.dispatchEvent(new MouseEvent('click', { bubbles: true })); };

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
  await until(() => document.querySelector('[data-click="openTrackerDetail"][data-id="t1"]') !== null, 'the tracker name');
  click(document.querySelector('[data-click="openTrackerDetail"][data-id="t1"]'));
  await until(() => detail().querySelector('[data-click="closeTrackerDetail"]') !== null, 'the Detail page');
  const posts = () => sent.filter(r => r.method === 'POST').map(r => r.path);
  click(detail().querySelector('[data-click="refreshSingle"]'));
  await until(() => posts().includes('/api/stats/t1/refresh'), 'the refresh');
  click(detail().querySelector('[data-click="recordTrackerLogin"]:not([data-clear])'));
  await until(() => posts().includes('/api/trackers/t1/logged-in'), 'the recorded login');
  click(detail().querySelector('[data-click="closeTrackerDetail"]'));
  assert.equal(detail().style.display, 'none');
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
