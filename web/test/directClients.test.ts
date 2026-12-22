// Run with `npm test` in web/.
// The clients read directly: when they are contacted, and their bars.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';
import type { AppSettings } from '../src/types.ts';

const el = <T extends HTMLElement = HTMLInputElement>(id: string) => document.getElementById(id) as T;
const pause = (ms: number) => new Promise(r => setTimeout(r, ms));
const stored = { qbittorrent_url: 'http://192.0.2.1:8080', qbittorrent_username: 'alice', qbittorrent_password: '••••••••' } as AppSettings;

type Component = typeof import('../src/components/directClients.ts');
/** The component with stand-ins for the page around it; calls lists what it asked for. */
let wired = false;
const calls: string[] = [];
let patched: Partial<AppSettings> | undefined;
let reloads = true;
let saving: Promise<void> | undefined;
async function component(): Promise<Component> {
  const qb = await import('../src/components/directClients.ts');
  calls.length = 0;
  if (!wired) {
    qb.initDirectClients({
      toast: m => { calls.push(`toast ${m}`); },
      loadSettings: async () => { calls.push('loadSettings'); return reloads; },
      patchSettings: async c => { patched = c; await saving; return { ok: true }; },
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
  type('s-qbittorrent-url', 'http://192.0.2.1:8080');
  type('s-qbittorrent-username', 'alice');
  type('s-qbittorrent-password', 'hal');
  type('s-deluge-url', 'http://192.0.2.1:8112');
  type('s-deluge-password', 'hal');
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
  el('s-qbittorrent-url').value = ' http://192.0.2.1:8080 ';
  el('s-qbittorrent-username').value = 'alice';
  el('s-qbittorrent-password').value = ' made up ';
  const first = qb.connectClient('qbittorrent');
  await Promise.all([qb.connectClient('qbittorrent'), qb.connectClient('qbittorrent')]);
  assert.equal(el<HTMLButtonElement>('s-qbittorrent-connect').disabled, true);
  let_go();
  await first;
  assert.deepEqual(sent, [{ method: 'POST', path: '/api/qbittorrent/connect',
    body: { url: 'http://192.0.2.1:8080', username: 'alice', password: ' made up ' } }]);
  assert.match(el('s-qbittorrent-status').textContent!, /Connected to qBittorrent v5\.1\.4/);
  assert.equal(el<HTMLButtonElement>('s-qbittorrent-connect').disabled, false);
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
    el('s-qbittorrent-url').value = 'http://192.0.2.1:8080';
    el('s-qbittorrent-password').value = 'typed';
    await qb.connectClient('qbittorrent');
    assert.match(el('s-qbittorrent-status').textContent!, says);
    assert.equal(el('s-qbittorrent-password').value, 'typed');
    assert.deepEqual(calls, []);
  }
});

test('nothing is sent without an address', async () => {
  const { sent } = openPage();
  const qb = await component();
  await qb.connectClient('qbittorrent');
  assert.deepEqual(sent, []);
  assert.match(el('s-qbittorrent-status').textContent!, /address first/);
});

test('the form shows the stored connection and whether it works', async () => {
  let error: string | undefined;
  const { sent } = openPage(() => ({ body: error ? { error } : { connection_status: 'connected' } }));
  const qb = await component();
  qb.fillClientForm('qbittorrent', stored);
  assert.equal(el('s-qbittorrent-password').value, stored.qbittorrent_password);
  assert.notEqual(el('s-qbittorrent-disconnect').style.display, 'none');
  await qb.checkClient('qbittorrent', stored);
  assert.equal(el('s-qbittorrent-status').textContent, 'Connected');
  error = 'login_refused';
  await qb.checkClient('qbittorrent', stored);
  assert.match(el('s-qbittorrent-status').textContent!, /didn’t accept/);
  // None set up: nothing to say, nothing asked.
  sent.length = 0;
  qb.fillClientForm('qbittorrent', {} as AppSettings);
  await qb.checkClient('qbittorrent', {} as AppSettings);
  assert.equal(el('s-qbittorrent-status').textContent, '');
  assert.equal(el('s-qbittorrent-disconnect').style.display, 'none');
  assert.deepEqual(sent, []);
});

test('Disconnect clears all three', async () => {
  openPage();
  const qb = await component();
  await qb.disconnectClient('qbittorrent');
  assert.deepEqual(calls, ['refreshBars']);
  assert.deepEqual(patched, { qbittorrent_url: '', qbittorrent_username: '', qbittorrent_password: '' });
});

// Deluge has no username, and its problems are its own.
test('Deluge beside qBittorrent', async () => {
  let answer: { status?: number; body: unknown } = { body: { version: '2.2.0' } };
  const { sent } = openPage(() => answer);
  const page = await component();
  page.fillClientForm('qbittorrent', stored);
  page.fillClientForm('deluge', {} as AppSettings);
  assert.equal(el('s-deluge-disconnect').style.display, 'none');
  el('s-deluge-url').value = 'http://192.0.2.1:8112';
  el('s-deluge-password').value = 'made up';
  await page.connectClient('deluge');
  assert.deepEqual(sent, [{ method: 'POST', path: '/api/deluge/connect',
    body: { url: 'http://192.0.2.1:8112', username: '', password: 'made up' } }]);
  assert.match(el('s-deluge-status').textContent!, /Connected to Deluge 2\.2\.0/);
  assert.equal(el('s-qbittorrent-status').textContent, '');
  assert.equal(el('s-qbittorrent-url').value, stored.qbittorrent_url);
  for (const [error, says] of [
    ['login_refused', /Deluge didn’t accept this password/],
    ['daemon_offline', /daemon.*Is deluged running/],
    ['daemon_not_chosen', /Connection Manager/],
    ['connection_error', /Deluge’s Web UI running/],
    ['redirected', /another one/],
  ] as const) {
    answer = { status: 502, body: { error } };
    el('s-deluge-url').value = 'http://192.0.2.1:8112';
    await page.connectClient('deluge');
    assert.match(el('s-deluge-status').textContent!, says);
  }
  await page.disconnectClient('deluge');
  assert.deepEqual(patched, { deluge_url: '', deluge_password: '' });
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
  assert.equal(names({ deluge_url: 'http://192.0.2.1:8112' }), 'deluge');
  assert.equal(names({ ...direct, deluge_url: 'http://192.0.2.1:8112' }), 'qbittorrent deluge');
  assert.equal(names({ ...direct, deluge_url: 'http://192.0.2.1:8112', deluge_bar_visible: false }), 'qbittorrent');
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

test('the bar’s dot follows every change, not only the first', async () => {
  openPage();
  const { buildQuiBarHTML, updateQuiBar } = await import('../src/components/qui.ts');
  const box = document.createElement('div');
  box.innerHTML = buildQuiBarHTML('deluge', 'Deluge');
  const bar = box.querySelector('.qui-inst-bar')!;
  const dot = box.querySelector('.sdot')!;
  const seen = [{ connection_status: 'connected' }, { error: 'daemon_offline' }, { connection_status: 'connected' }, { connection_status: 'firewalled' }, { connection_status: 'disconnected' }]
    .map(data => { updateQuiBar(bar, data); return ['green', 'red', 'amber'].filter(c => dot.classList.contains(c)).join(); });
  assert.deepEqual(seen, ['green', 'red', 'green', 'amber', 'amber']);
});

test('queued torrents have a number of their own where there are any', async () => {
  openPage();
  const { buildQuiBarHTML, updateQuiBar } = await import('../src/components/qui.ts');
  const box = document.createElement('div');
  box.innerHTML = buildQuiBarHTML('deluge', 'Deluge');
  const bar = box.querySelector('.qui-inst-bar')!;
  const pill = box.querySelector<HTMLElement>('.qi-queued-pill')!;
  const shown = (data: Record<string, unknown>) => { updateQuiBar(bar, data); return pill.style.display === 'none' ? '' : box.querySelector('.qi-queued')!.textContent; };
  assert.equal(shown({ queued: 495 }), '495');
  assert.equal(shown({ queued: 0 }), '');
  assert.equal(shown({}), '', 'qui has no such number');
  shown({ queued: 3 });
  assert.equal(shown({ error: 'daemon_offline' }), '');
});

// The connection is saved by then: clearing the form would look like it isn't.
test('settings that can’t be reloaded leave the form as it was', async () => {
  openPage(() => ({ body: { version: '2.2.0' } }));
  const page = await component();
  reloads = false;
  try {
    el('s-deluge-url').value = 'http://192.0.2.1:8112';
    el('s-deluge-password').value = 'made up';
    await page.connectClient('deluge');
    assert.equal(el('s-deluge-url').value, 'http://192.0.2.1:8112');
    assert.equal(el('s-deluge-password').value, 'made up');
    assert.match(el('s-deluge-status').textContent!, /Connected.*reload the page/i);
  } finally { reloads = true; }
});

test('an answer about the old connection doesn’t overwrite the new one', async () => {
  let let_go = () => {};
  const held = new Promise<void>(r => { let_go = r; });
  openPage(async r => {
    if (r.path.endsWith('/stats')) { await held; return { body: { error: 'connection_error' } }; }
    return { body: { version: '2.2.0' } };
  });
  const page = await component();
  const check = page.checkClient('deluge', { deluge_url: 'http://192.0.2.1:8112' } as AppSettings);
  el('s-deluge-url').value = 'http://192.0.2.9:8112';
  await page.connectClient('deluge');
  let_go();
  await check;
  assert.match(el('s-deluge-status').textContent!, /Connected to Deluge 2\.2\.0/);
});

// Whichever finished last would win: a Connect still out would save again what
// Disconnect had just removed.
test('Connect and Disconnect wait for each other', async () => {
  let let_go = () => {};
  const held = new Promise<void>(r => { let_go = r; });
  const { sent } = openPage(async () => { await held; return { body: { version: '2.2.0' } }; });
  const page = await component();
  const off = () => ['connect', 'disconnect'].map(b => el<HTMLButtonElement>(`s-deluge-${b}`).disabled);
  el('s-deluge-url').value = 'http://192.0.2.1:8112';
  const connecting = page.connectClient('deluge');
  patched = undefined;
  await page.disconnectClient('deluge');
  assert.equal(patched, undefined);
  assert.deepEqual(off(), [true, true]);
  let_go();
  await connecting;
  assert.deepEqual(off(), [false, false]);

  let saved = () => {};
  saving = new Promise<void>(r => { saved = r; });
  try {
    sent.length = 0;
    const leaving = page.disconnectClient('deluge');
    el('s-deluge-url').value = 'http://192.0.2.1:8112';
    await page.connectClient('deluge');
    assert.deepEqual(sent, []);
    assert.deepEqual(off(), [true, true]);
    saved();
    await leaving;
    assert.deepEqual(off(), [false, false]);
  } finally { saving = undefined; }
});
