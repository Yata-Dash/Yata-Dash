// Run with `npm test` in web/.
// Settings → Trackers: each row's buttons, the favicon fallback and the
// Prowlarr import list, clicked as a user would (their actions are in
// utils/actions.ts, registered by trackersTab.ts).
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const ODD = "bob's";
let refuse = ''; // the indexer the server won't add
const page = openPage(r => {
  if (r.method === 'POST' && r.path.endsWith('/test')) return { body: { api: { ok: true }, scrape: { ok: true } } };
  if (r.method === 'PUT' || r.method === 'DELETE') return { body: { ok: true } };
  if (r.method === 'POST' && r.path === '/api/trackers') return r.body.name === refuse ? { status: 400, body: { error: 'no' } } : { body: { id: 'new' } };
  if (r.path === '/api/prowlarr/indexers') return { body: [
    { name: 'Alice', base_url: 'https://alice.example.com', privacy: 'private', has_api_key: false },
    { name: 'Carol', base_url: 'https://carol.example.com', privacy: 'public', has_api_key: false },
    { name: 'Dave', base_url: 'https://dave.example.com', privacy: 'private', has_api_key: false, api_key_masked: true },
    { name: 'Erin', base_url: 'https://erin.example.com', privacy: 'private', has_api_key: true, api_key: 'k', api_key_masked: false },
  ] };
  return undefined;
});
const tab = await import('../src/components/trackersTab.ts');
const { appSettings } = await import('../src/state.ts');
appSettings.show_favicons = true;

const reloads: string[] = [];
const deps = {
  loadTrackers: async () => { reloads.push('trackers'); },
  refreshSingle: async () => {},
  loadScrapeStatus: async () => {},
  toast: () => {},
};
const trackers = [
  { id: 'alice', name: 'Alice', url: 'https://alice.example.com', type: 'unit3d', enabled: true },
  { id: ODD, name: 'Bob', url: 'https://bob.example.com', type: 'unit3d', enabled: true },
] as any[];
const $ = (sel: string) => page.document.querySelector<HTMLElement>(sel);
const row = (id: string) => [...page.document.querySelectorAll<HTMLElement>('#trk-tbody tr')].find(r => r.id === `trk-row-${id}`)!;
const click = (el: Element | null) => { assert.ok(el, 'the button is there'); el!.dispatchEvent(new MouseEvent('click', { bubbles: true })); };
const writes = () => page.sent.filter(r => r.method !== 'GET').map(r => `${r.method} ${r.path}`);

beforeEach(() => {
  page.sent.length = 0;
  reloads.length = 0;
  tab.trkCancelDelete();
  tab.renderTrackersTable(trackers, deps);
});

test("each row's Test button tests its own tracker, whatever its ID", async () => {
  click(row(ODD).querySelector('[data-click="trkTest"]'));
  await until(() => writes().length > 0, 'the test request');
  assert.deepEqual(writes(), [`POST /api/trackers/${ODD}/test`]);
});

test('the enabled switch turns its tracker off', async () => {
  click(row('alice').querySelector('[role="switch"]'));
  await until(() => reloads.length > 0, 'the reload after the change');
  assert.deepEqual(writes(), ['PUT /api/trackers/alice']);
  assert.deepEqual(page.sent.find(r => r.method === 'PUT')!.body, { enabled: false });
});

test('Delete asks first: Cancel keeps the tracker, and Delete removes it', async () => {
  click(row(ODD).querySelector('[data-click="trkAskDelete"]'));
  click(row(ODD).querySelector('[data-click="trkCancelDelete"]'));
  assert.equal(row(ODD).querySelector('[data-click="trkConfirmDelete"]'), null, 'Cancel put the row back');
  click(row(ODD).querySelector('[data-click="trkAskDelete"]'));
  click(row(ODD).querySelector('[data-click="trkConfirmDelete"]'));
  await until(() => reloads.length > 0, 'the reload after the delete');
  assert.deepEqual(writes(), [`DELETE /api/trackers/${ODD}`]);
});

test("an opted-out tracker's row says why, and only deletes", async () => {
  const gone = { id: 'gone', name: 'Carol', url: '', type: '', enabled: true, targets: null, opted_out: true, opted_out_note: 'Asked in <May>.' } as any;
  tab.renderTrackersTable([...trackers, gone], deps);
  assert.match(row('gone').textContent ?? '', /Carol.*opted out.*asked not to be supported by Yata.*Asked in <May>\./s);
  assert.deepEqual([...row('gone').querySelectorAll<HTMLElement>('button, a, img')].map(b => b.dataset['click']), ['trkAskDelete']);
  // "Test All" passes it by.
  await tab.testAllTrackers();
  assert.deepEqual(writes(), ['POST /api/trackers/alice/test', `POST /api/trackers/${ODD}/test`]);
  page.sent.length = 0;
  click(row('gone').querySelector('[data-click="trkAskDelete"]'));
  click(row('gone').querySelector('[data-click="trkConfirmDelete"]'));
  await until(() => reloads.length > 0, 'the reload after the delete');
  assert.deepEqual(writes(), ['DELETE /api/trackers/gone']);
});

test("a favicon that doesn't load becomes a placeholder", () => {
  const img = row('alice').querySelector('img.trk-fav')!;
  img.dispatchEvent(new Event('error'));
  assert.equal(img.isConnected, false);
  assert.ok(row('alice').querySelector('.trk-fav-ph'));
});

test('ticking an indexer counts it on the Import button', async () => {
  (page.document.getElementById('prowlarr-url') as HTMLInputElement).value = 'http://192.0.2.1:8080';
  (page.document.getElementById('prowlarr-key') as HTMLInputElement).value = 'k';
  await tab.fetchImportIndexers('prowlarr');
  const btn = $('#prowlarr-import-btn') as HTMLButtonElement;
  assert.equal(btn.textContent, 'Import 1 selected');
  const box = page.document.querySelector<HTMLInputElement>('#prowlarr-results .prowlarr-check')!;
  box.checked = true;
  box.dispatchEvent(new Event('change', { bubbles: true }));
  assert.equal(btn.textContent, 'Import 2 selected');
  assert.equal(btn.disabled, false);
});

test('a key masked by Prowlarr is labelled, and its indexer is not ticked', async () => {
  (page.document.getElementById('prowlarr-url') as HTMLInputElement).value = 'http://192.0.2.1:8080';
  (page.document.getElementById('prowlarr-key') as HTMLInputElement).value = 'k';
  await tab.fetchImportIndexers('prowlarr');
  const entry = (name: string) => [...page.document.querySelectorAll<HTMLElement>('#prowlarr-results .prowlarr-row')]
    .find(r => r.querySelector('.prowlarr-name')?.textContent === name)!;
  const ticked = (name: string) => entry(name).querySelector<HTMLInputElement>('.prowlarr-check')!.checked;
  assert.equal(entry('Dave').querySelector('.prowlarr-badge.masked')?.textContent, 'key masked by Prowlarr');
  assert.equal(entry('Dave').querySelector('.prowlarr-badge.key'), null);
  assert.equal(ticked('Dave'), false);
  assert.equal(entry('Erin').querySelector('.prowlarr-badge.masked'), null);
  assert.equal(ticked('Erin'), true);
});

test('a key pasted for a masked indexer ticks it, is imported, and is kept if that fails', async () => {
  (page.document.getElementById('prowlarr-url') as HTMLInputElement).value = 'http://192.0.2.1:8080';
  (page.document.getElementById('prowlarr-key') as HTMLInputElement).value = 'k';
  await tab.fetchImportIndexers('prowlarr');
  const boxes = () => [...page.document.querySelectorAll<HTMLInputElement>('#prowlarr-results .prowlarr-ask-key')];
  const ticked = () => [...page.document.querySelectorAll<HTMLInputElement>('#prowlarr-results .prowlarr-check')].map(c => c.checked);
  const type = (value: string) => { boxes()[0]!.value = value; boxes()[0]!.dispatchEvent(new Event('input', { bubbles: true })); };
  const added = () => page.sent.filter(r => r.method === 'POST' && r.path === '/api/trackers').map(r => [r.body.name, r.body.api_key]);

  assert.deepEqual(boxes().map(b => b.getAttribute('aria-label')), ['API key for Dave'], 'only the masked one asks');
  type(' dave-key ');
  assert.deepEqual(ticked(), [false, false, true, true]);
  assert.equal($('#prowlarr-import-btn')!.textContent, 'Import 2 selected');
  type('');
  assert.deepEqual(ticked(), [false, false, false, true]);

  type('dave-key');
  refuse = 'Dave';
  await tab.importSelected('prowlarr');
  assert.deepEqual(added(), [['Dave', 'dave-key'], ['Erin', 'k']]);
  assert.equal(boxes()[0]!.value, 'dave-key', 'still there to try again');
  assert.equal($('#prowlarr-import-btn')!.textContent, 'Import 1 selected');

  refuse = '';
  await tab.importSelected('prowlarr');
  assert.deepEqual(added().at(-1), ['Dave', 'dave-key']);
  assert.equal(boxes().length, 0, 'an added one asks no more');
});

test('a running import cannot be changed or started again, and leaves an unticked row unticked', async () => {
  (page.document.getElementById('prowlarr-url') as HTMLInputElement).value = 'http://192.0.2.1:8080';
  (page.document.getElementById('prowlarr-key') as HTMLInputElement).value = 'k';
  await tab.fetchImportIndexers('prowlarr');
  const inputs = () => [...page.document.querySelectorAll<HTMLInputElement>('#prowlarr-results input')];
  const checks = () => [...page.document.querySelectorAll<HTMLInputElement>('#prowlarr-results .prowlarr-check')];
  const key = () => page.document.querySelector<HTMLInputElement>('#prowlarr-results .prowlarr-ask-key')!;
  const btn = $('#prowlarr-import-btn') as HTMLButtonElement;
  const fetchBtn = $('#prowlarr-fetch-btn') as HTMLButtonElement;
  key().value = 'dave-key';
  key().dispatchEvent(new Event('input', { bubbles: true }));
  checks()[2]!.checked = false; // Dave, left out after all
  checks()[0]!.checked = true;  // Alice, without a key

  page.sent.length = 0;
  const running = tab.importSelected('prowlarr');
  assert.ok(inputs().every(i => i.disabled) && fetchBtn.disabled, 'the list is locked');
  key().dispatchEvent(new Event('input', { bubbles: true }));
  assert.equal(btn.disabled, true);
  assert.equal(btn.textContent, 'Importing…');
  await tab.importSelected('prowlarr');
  await running;
  assert.deepEqual(page.sent.filter(r => r.method === 'POST').map(r => r.body.name), ['Alice', 'Erin'], 'each added once');
  assert.deepEqual(checks().map(c => c.checked), [false, false, false, false]);
  assert.equal(key().value, 'dave-key');
  assert.ok(!key().disabled && !fetchBtn.disabled, 'and unlocked after');
});
