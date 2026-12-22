// Run with `npm test` in web/.
// A qBittorrent read directly: when it is contacted, and its bar.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';
import type { AppSettings } from '../src/types.ts';

const el = <T extends HTMLElement = HTMLInputElement>(id: string) => document.getElementById(id) as T;
const pause = (ms: number) => new Promise(r => setTimeout(r, ms));
const stored = { qbittorrent_url: 'http://192.0.2.1:8080', qbittorrent_username: 'alice', qbittorrent_password: '••••••••' } as AppSettings;

type Component = typeof import('../src/components/qbittorrent.ts');
/** The component with stand-ins for the page around it; calls lists what it asked for. */
let wired = false;
const calls: string[] = [];
let patched: Partial<AppSettings> | undefined;
async function component(): Promise<Component> {
  const qb = await import('../src/components/qbittorrent.ts');
  calls.length = 0;
  if (!wired) {
    qb.initQBittorrent({
      toast: m => { calls.push(`toast ${m}`); },
      loadSettings: async () => { calls.push('loadSettings'); },
      patchSettings: async c => { patched = c; return { ok: true }; },
      refreshBars: () => { calls.push('refreshBars'); },
    });
    wired = true;
  }
  return qb;
}

// Five wrong logins make qBittorrent block Yata's address for an hour, so half
// a password must never be sent. The other settings save as they are typed.
test('typing a login saves nothing and contacts nothing', async () => {
  const { sent } = openPage(r => r.method === 'PATCH' ? { body: {} } : undefined);
  const page = await import('../src/components/settingsPage.ts');
  const deps = new Proxy({}, { get: () => async () => {} });
  page.openSettingsPage({ qui_enabled_instances: [] } as unknown as AppSettings, deps as Parameters<typeof page.openSettingsPage>[1]);
  page.wireSettingsAutoSave();
  sent.length = 0;
  const type = (id: string, value: string) => {
    el(id).value = value;
    for (const kind of ['input', 'change']) el(id).dispatchEvent(new Event(kind, { bubbles: true }));
  };
  type('s-qbit-url', 'http://192.0.2.1:8080');
  type('s-qbit-user', 'alice');
  type('s-qbit-pass', 'hal');
  await pause(900);
  assert.deepEqual(sent, []);
  type('s-qui-url', 'http://192.0.2.1:7476');
  await until(() => sent.length > 0, 'an ordinary setting to save');
  assert.deepEqual(Object.keys(sent[0].body as object), ['qui_url']);
});

test('Connect sends one login, however often it is pressed', async () => {
  let let_go = () => {};
  const held = new Promise<void>(r => { let_go = r; });
  const { sent } = openPage(async () => { await held; return { body: { version: 'v5.1.4' } }; });
  const qb = await component();
  el('s-qbit-url').value = ' http://192.0.2.1:8080 ';
  el('s-qbit-user').value = 'alice';
  el('s-qbit-pass').value = ' made up ';
  const first = qb.connectQBittorrent();
  await Promise.all([qb.connectQBittorrent(), qb.connectQBittorrent()]);
  assert.equal(el<HTMLButtonElement>('s-qbit-connect').disabled, true);
  let_go();
  await first;
  assert.deepEqual(sent, [{ method: 'POST', path: '/api/qbittorrent/connect',
    body: { url: 'http://192.0.2.1:8080', username: 'alice', password: ' made up ' } }]);
  assert.match(el('s-qbit-status').textContent!, /Connected to qBittorrent v5\.1\.4/);
  assert.equal(el<HTMLButtonElement>('s-qbit-connect').disabled, false);
  assert.deepEqual(calls, ['loadSettings', 'refreshBars']);
});

test('a refusal says what to do, and keeps what was typed', async () => {
  for (const [error, says] of [
    ['login_refused', /didn’t accept this username and password.*blocks Yata/],
    ['login_blocked', /blocked Yata’s address/],
    ['key_refused', /API key.*5\.2/],
    ['connection_error', /Web UI switched on/],
    ['password_needed', /different address/],
    ['http_502', /http_502/],
  ] as const) {
    openPage(() => ({ status: 502, body: { error } }));
    const qb = await component();
    el('s-qbit-url').value = 'http://192.0.2.1:8080';
    el('s-qbit-pass').value = 'typed';
    await qb.connectQBittorrent();
    assert.match(el('s-qbit-status').textContent!, says);
    assert.equal(el('s-qbit-pass').value, 'typed');
    assert.deepEqual(calls, []);
  }
});

test('nothing is sent without an address', async () => {
  const { sent } = openPage();
  const qb = await component();
  await qb.connectQBittorrent();
  assert.deepEqual(sent, []);
  assert.match(el('s-qbit-status').textContent!, /address first/);
});

test('the form shows the stored connection and whether it works', async () => {
  let error: string | undefined;
  const { sent } = openPage(() => ({ body: error ? { error } : { connection_status: 'connected' } }));
  const qb = await component();
  qb.fillQBittorrentForm(stored);
  assert.equal(el('s-qbit-pass').value, stored.qbittorrent_password);
  assert.notEqual(el('s-qbit-disconnect').style.display, 'none');
  await qb.checkQBittorrent(stored);
  assert.equal(el('s-qbit-status').textContent, 'Connected');
  error = 'login_refused';
  await qb.checkQBittorrent(stored);
  assert.match(el('s-qbit-status').textContent!, /didn’t accept/);
  // None set up: nothing to say, nothing asked.
  sent.length = 0;
  qb.fillQBittorrentForm({} as AppSettings);
  await qb.checkQBittorrent({} as AppSettings);
  assert.equal(el('s-qbit-status').textContent, '');
  assert.equal(el('s-qbit-disconnect').style.display, 'none');
  assert.deepEqual(sent, []);
});

test('Disconnect clears all three', async () => {
  openPage();
  const qb = await component();
  await qb.disconnectQBittorrent();
  assert.deepEqual(calls, ['refreshBars']);
  assert.deepEqual(patched, { qbittorrent_url: '', qbittorrent_username: '', qbittorrent_password: '' });
});

test('which bars show', async () => {
  openPage();
  const { quiBarsHTML } = await import('../src/components/qui.ts');
  const names = (s: Partial<AppSettings>) => {
    const box = document.createElement('div');
    box.innerHTML = quiBarsHTML(s as AppSettings, [{ id: 3, name: 'Seedbox', connected: true, host: '' }]);
    return [...box.querySelectorAll('.qui-inst-bar')].map(b => b.getAttribute('data-inst-id')).join(' ')
      || (box.textContent!.includes('No torrent client connected') ? 'none connected' : '');
  };
  const direct = { qbittorrent_url: 'http://192.0.2.1:8080' };
  assert.equal(names({}), 'none connected');
  assert.equal(names({ qui_bars_visible: false }), '');
  assert.equal(names({ qui_enabled_instances: [3, 4] }), '3 4');
  assert.equal(names({ ...direct }), 'qbittorrent');
  assert.equal(names({ ...direct, qui_bars_visible: false }), 'qbittorrent');
  assert.equal(names({ ...direct, qbittorrent_bar_visible: null }), 'qbittorrent');
  assert.equal(names({ ...direct, qbittorrent_bar_visible: false }), '');
  assert.equal(names({ ...direct, qui_enabled_instances: [3] }), '3 qbittorrent');
  assert.equal(names({ ...direct, qui_enabled_instances: [3], qbittorrent_bar_visible: false }), '3');
});

test('each bar gets its own numbers, and a hidden one asks for none', async () => {
  const { sent } = openPage(r => ({ body: r.path === '/api/qbittorrent/stats'
    ? { connection_status: 'connected', seeding: 12, free_space_on_disk: null, unregistered: null, global_ratio: '-' }
    : { connection_status: 'connected', seeding: 7, free_space_on_disk: 1024 } }));
  const { renderQuiBars, refreshQuiStats } = await import('../src/components/qui.ts');
  const both = { qui_enabled_instances: [3], qbittorrent_url: 'http://192.0.2.1:8080' } as AppSettings;
  renderQuiBars(both, []);
  await refreshQuiStats(both);
  const cell = (id: string, cls: string) => document.querySelector(`#qui-bars-grid [data-inst-id="${id}"] ${cls}`)!.textContent;
  assert.equal(cell('3', '.qi-seeding'), '7');
  assert.equal(cell('qbittorrent', '.qi-seeding'), '12');
  assert.equal(cell('qbittorrent', '.qi-free-space'), '—');
  assert.equal(cell('qbittorrent', '.qi-global-ratio'), '—');
  sent.length = 0;
  await refreshQuiStats({ ...both, qbittorrent_bar_visible: false });
  assert.deepEqual(sent.map(r => r.path), ['/api/qui/stats?id=3']);
});
