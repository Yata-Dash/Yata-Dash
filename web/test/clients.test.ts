// Run with `npm test` in web/.
// The torrent clients in Settings → Integrations, as they are clicked: what is
// sent and when, against a stand-in for /api/clients. And their bars.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until, type Reply, type Sent } from './page.ts';
import type { AppSettings, TorrentClient } from '../src/types.ts';

const MASK = '••••••••';
const client = (id: string, more: Partial<TorrentClient> = {}): TorrentClient =>
  ({ id, kind: 'qbittorrent', name: id, enabled: true, bar: true, url: `http://${id}.example.com`, username: 'alice', password: MASK, instances: [], ...more });
const qui = (id: string, instances: number[], more: Partial<TorrentClient> = {}) => client(id, { kind: 'qui', username: '', instances, ...more });

/** The stored clients, and answers that differ from what the server would say. */
const server = { clients: [] as TorrentClient[], answer: (_: Sent): Reply | undefined | Promise<Reply | undefined> => undefined };
const INSTANCES = [{ id: 1, name: 'Home', connected: true, host: 'http://qb.example.com' }, { id: 2, name: 'VPS', connected: false, host: '' }, { id: 5, name: 'Old', connected: false, host: '', isActive: false }];
const { document, sent } = openPage(async r => {
  const said = await server.answer(r);
  if (said) return said;
  const [, , , id = '', what] = r.path.split(/[/?]/);
  const list = server.clients;
  if (what === 'stats') return { body: { connection_status: 'connected' } };
  if (what === 'instances') return { body: INSTANCES };
  if (what === 'same') return { body: { same_as: '' } };
  if (r.method === 'POST') {
    const { kind, ...login } = r.body;
    list.push(client('made', { kind, name: kind, instances: kind === 'qui' ? [1, 2] : [], ...login, password: MASK }));
    return { body: { id: 'made', torrent_clients: list, version: kind === 'qui' ? '' : 'v5.1.4' } };
  }
  const at = list.findIndex(c => c.id === id);
  if (at < 0) return { status: 404, body: { error: 'removed elsewhere' } };
  if (r.method === 'DELETE') {
    list.splice(at, 1);
    for (const c of list) if (c.backup_for?.split('/')[0] === id) delete c.backup_for;
  } else Object.assign(list[at], r.body, r.body.url ? { password: MASK } : {});
  return { body: { id, torrent_clients: list, version: 'v5.1.4' } };
});
const state = await import('../src/state.ts');
const clients = await import('../src/components/clients.ts');

const toasts: string[] = [];
let bars = 0;
clients.initClients({
  toast: m => { toasts.push(m); },
  loadSettings: async () => { state.setAppSettings({ torrent_clients: structuredClone(server.clients) } as AppSettings); return true; },
  refreshBars: () => { bars++; },
});

const card = (id: string) => document.querySelector<HTMLElement>(`[data-client-card="${id}"]`);
const cards = () => [...document.querySelectorAll<HTMLElement>('[data-client-card]')].map(e => e.dataset['clientCard']).join(' ');
const field = (id: string, name: string) => document.getElementById(`client-${id}-${name}`) as HTMLInputElement;
const press = (id: string, action: string) => card(id)!.querySelector<HTMLElement>(`[data-click="${action}"]`)!.click();
const status = (id: string) => card(id)?.querySelector('.client-status')?.textContent ?? '';
const short = (id: string) => card(id)!.querySelector('.client-short')!.textContent;
const changed = () => sent.filter(r => r.method !== 'GET').map(r => [r.method, r.path.replace('/api/clients', ''), r.body]);
const pause = (ms: number) => new Promise(r => setTimeout(r, ms));
const type = (el: HTMLInputElement, value: string) => {
  el.value = value;
  for (const kind of ['input', 'change']) el.dispatchEvent(new Event(kind, { bubbles: true }));
};
const shown = (id: string) => document.getElementById(id)!.style.display !== 'none';

/** Open the tab with these stored, and wait for the first look at each. */
async function open(...stored: TorrentClient[]): Promise<void> {
  server.clients = stored;
  state.setAppSettings({ torrent_clients: structuredClone(stored) } as AppSettings);
  clients.renderClients();
  await pause(10);
  sent.length = toasts.length = bars = 0;
}
beforeEach(() => { server.answer = () => undefined; });

test('each client has a card that says how it is doing', async () => {
  server.answer = r => r.path.includes('down') ? { body: { error: 'login_refused' } } : undefined;
  await open(client('Seedbox'), client('down', { kind: 'deluge', name: 'Deluge' }), client('off', { enabled: false }), qui('q', [1]));
  assert.equal(cards(), 'Seedbox down off q');
  assert.deepEqual(['Seedbox', 'down', 'off', 'q'].map(short), ['Connected', 'Login not accepted', '', 'Connected']);
  const says = (id: string, part: string) => card(id)!.querySelector(part)!.textContent;
  assert.equal(says('Seedbox', '.client-kind'), 'qBittorrent');
  assert.equal(says('down', '.client-kind'), '', 'its name says it already');
  assert.equal(says('Seedbox', '.client-url'), 'http://Seedbox.example.com');
  assert.deepEqual(['Seedbox', 'off'].map(id => card(id)!.classList.contains('is-off')), [false, true]);
  assert.equal(document.querySelectorAll('[data-client-card] input').length, 0, 'closed');
  assert.ok(!shown('s-clients-none'));

  await open();
  assert.equal(cards(), '');
  assert.ok(shown('s-clients-none') && shown('s-clients-add'));
});

test('one that is switched off isn’t asked how it is doing', async () => {
  await open();
  server.clients = [client('off', { enabled: false }), qui('q', [1], { enabled: false })];
  state.setAppSettings({ torrent_clients: server.clients } as AppSettings);
  clients.renderClients();
  await pause(10);
  press('q', 'editClient');
  assert.match(card('q')!.querySelector('.qui-inst-list')!.textContent!, /Switch it on/);
  assert.deepEqual(sent, []);
});

test('the switch says whether it is read', async () => {
  await open(client('a'), qui('q', [1], { enabled: false }));
  press('a', 'toggleClient');
  await until(() => card('a')!.classList.contains('is-off'), 'a to go off');
  assert.equal(short('a'), '');
  press('q', 'toggleClient');
  await until(() => short('q') === 'Connected', 'q to be read');
  assert.deepEqual(changed(), [['PATCH', '/a', { enabled: false }], ['PATCH', '/q', { enabled: true }]]);
  assert.equal(card('q')!.querySelector('.client-on')!.getAttribute('aria-checked'), 'true');
  assert.ok(bars >= 2);
});

test('a change that is refused shows what is stored, and why', async () => {
  await open(client('a'));
  server.answer = r => r.method === 'PATCH' ? { status: 500, body: { error: 'disk full' } } : undefined;
  press('a', 'toggleClient');
  await until(() => toasts.length > 0, 'the reason');
  assert.deepEqual(toasts, ['disk full']);
  assert.ok(card('a')!.querySelector('.client-on')!.classList.contains('on'));
  assert.equal(bars, 0);
});

test('one removed in another tab goes from the page', async () => {
  await open(client('a'), client('b'));
  server.clients = [client('b')];
  press('a', 'toggleClient');
  await until(() => cards() === 'b', 'its card to go');
});

// ── The options ─────────────────────────────────────────────────────────────

test('Edit opens one at a time, and Done closes it', async () => {
  await open(client('a'), client('b', { kind: 'deluge' }));
  press('a', 'editClient');
  assert.equal(field('a', 'url').value, 'http://a.example.com');
  assert.equal(field('a', 'username').value, 'alice');
  assert.equal(field('a', 'password').value, MASK);
  assert.equal(status('a'), 'Connected');
  press('b', 'editClient');
  assert.equal(field('a', 'url'), null);
  assert.equal(field('b', 'username'), null, 'Deluge has none');
  press('b', 'closeClient');
  assert.equal(field('b', 'url'), null);
  assert.deepEqual(changed(), []);
});

test('a name, the bar and the instances are saved as they are changed', async () => {
  await open(qui('q', [1]));
  press('q', 'editClient');
  const boxes = () => [...card('q')!.querySelectorAll<HTMLInputElement>('.qui-inst-toggle')];
  await until(() => boxes().length === 3, 'the instances');
  assert.deepEqual(boxes().map(b => b.checked), [true, false, false]);
  assert.match(card('q')!.querySelector('.qui-inst-list')!.textContent!, /Home[\s\S]*VPS[\s\S]*Old[\s\S]*switched off in qui/);
  field('q', 'url').value = 'http://half-typed';
  boxes()[1].click();
  type(field('q', 'name'), 'Seedbox');
  press('q', 'toggleClientBar');
  await until(() => changed().length === 3, 'all three');
  assert.deepEqual(changed(), [['PATCH', '/q', { instances: [1, 2] }], ['PATCH', '/q', { name: 'Seedbox' }], ['PATCH', '/q', { bar: false }]]);
  await until(() => card('q')!.querySelector('.client-bar')!.getAttribute('aria-checked') === 'false', 'the switch');
  assert.equal(card('q')!.querySelector('.set-card-name')!.textContent, 'Seedbox');
  assert.equal(field('q', 'url').value, 'http://half-typed', 'what is being typed stays');
});

test('instances ticked in quick succession are all kept', async () => {
  await open(qui('q', [1]));
  press('q', 'editClient');
  const boxes = () => [...card('q')!.querySelectorAll<HTMLInputElement>('.qui-inst-toggle')];
  await until(() => boxes().length === 3, 'the instances');
  let answered = 0;
  server.answer = async r => { if (r.method === 'PATCH') { await pause(20); answered++; } return undefined; };
  boxes()[1].click();
  await pause(1);
  boxes()[2].click();
  await until(() => answered === 1, 'the first answer');
  await pause(5);
  assert.deepEqual(boxes().map(b => b.checked), [true, true, true]);
  await until(() => answered === 2, 'the second');
  assert.deepEqual(changed().map(c => c[2]), [{ instances: [1, 2] }, { instances: [1, 2, 5] }]);
});

test('Delete asks first', async () => {
  await open(client('a'), client('b'));
  press('a', 'askDeleteClient');
  assert.match(card('a')!.textContent!, /Delete a\?/);
  press('a', 'keepClient');
  assert.ok(!/Delete a\?/.test(card('a')!.textContent!));
  assert.deepEqual(changed(), []);
  press('a', 'askDeleteClient');
  press('a', 'deleteClient');
  await until(() => cards() === 'b', 'its card to go');
  assert.deepEqual(changed(), [['DELETE', '/a', undefined]]);
  assert.equal(bars, 1);
});

// ── Connecting ──────────────────────────────────────────────────────────────

// Five wrong logins make qBittorrent block Yata's address for an hour, so half
// a password must never be sent. The settings around it save as they are typed.
test('typing a login saves nothing and contacts nothing', async () => {
  const page = await import('../src/components/settingsPage.ts');
  await open(client('a'));
  const later = async () => {};
  page.openSettingsPage(state.appSettings, new Proxy({}, { get: () => later }) as Parameters<typeof page.openSettingsPage>[1]);
  page.wireSettingsAutoSave();
  press('a', 'editClient');
  document.getElementById('s-clients-add')!.click();
  await pause(10);
  sent.length = 0;
  for (const id of ['a', '+']) { type(field(id, 'url'), 'http://192.0.2.1:8080'); type(field(id, 'password'), 'hal'); }
  await pause(900);
  assert.deepEqual(sent, []);
  type(document.getElementById('s-qui-refresh') as HTMLInputElement, '20');
  await until(() => sent.length > 0, 'an ordinary setting to save');
  assert.deepEqual(sent[0].body, { qui_refresh_seconds: 20 });
});

test('a new client is saved by connecting to it', async () => {
  await open(client('a'));
  document.getElementById('s-clients-add')!.click();
  assert.equal(cards(), 'a +');
  assert.ok(!shown('s-clients-add'));
  const kinds = () => [...card('+')!.querySelectorAll<HTMLElement>('.seg-btn')];
  assert.deepEqual(kinds().map(b => b.textContent), ['qui', 'qBittorrent', 'Deluge']);
  assert.equal(field('+', 'username'), null);
  kinds()[1].click();
  assert.deepEqual(kinds().map(b => b.getAttribute('aria-pressed')), ['false', 'true', 'false']);

  press('+', 'connectClient');
  assert.match(status('+'), /address first/);
  assert.deepEqual(sent, []);

  field('+', 'url').value = ' http://192.0.2.1:8080 ';
  field('+', 'username').value = 'alice';
  field('+', 'password').value = ' made up ';
  press('+', 'connectClient');
  await until(() => cards() === 'a made', 'the new card');
  assert.deepEqual(changed(), [['POST', '', { kind: 'qbittorrent', url: 'http://192.0.2.1:8080', username: 'alice', password: ' made up ' }]]);
  assert.equal(status('made'), 'Connected to qBittorrent v5.1.4');
  assert.equal(field('made', 'password').value, MASK);
  assert.ok(field('made', 'name'), 'open, to name it');
  assert.ok(shown('s-clients-add'));
  assert.equal(bars, 1);
});

test('a new qui shows its instances', async () => {
  await open();
  document.getElementById('s-clients-add')!.click();
  assert.match(card('+')!.textContent!, /Settings → API keys.*Instances and Torrents at read/);
  field('+', 'url').value = 'http://192.0.2.1:7476';
  field('+', 'password').value = 'made up';
  press('+', 'connectClient');
  await until(() => card('made')?.querySelectorAll('.qui-inst-toggle').length === 3, 'the instances');
  assert.equal(card('made')!.querySelectorAll('.qui-inst-toggle:checked').length, 2);
  assert.equal(status('made'), 'Connected to qui');
});

test('Cancel takes the new card away', async () => {
  await open();
  document.getElementById('s-clients-add')!.click();
  press('+', 'cancelNewClient');
  assert.equal(cards(), '');
  assert.ok(shown('s-clients-none') && shown('s-clients-add'));
});

test('Connect sends one login, however often it is pressed', async () => {
  let let_go = () => {};
  const held = new Promise<void>(r => { let_go = r; });
  await open(client('a'), client('b'));
  press('a', 'editClient');
  await pause(10);
  server.answer = async r => { if (r.method === 'PATCH') await held; return undefined; };
  sent.length = 0;
  const first = clients.connect('a');
  await Promise.all([clients.connect('a'), clients.connect('a')]);
  field('a', 'url').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
  const button = card('a')!.querySelector<HTMLButtonElement>('[data-click="connectClient"]')!;
  assert.ok(button.disabled);
  press('b', 'toggleClient'); // waits its turn
  let_go();
  await first;
  assert.ok(!button.disabled);
  assert.equal(status('a'), 'Connected to qBittorrent v5.1.4');
  await until(() => card('b')!.classList.contains('is-off'), 'b to go off');
  assert.deepEqual(changed(), [['PATCH', '/a', { url: 'http://a.example.com', username: 'alice', password: MASK }], ['PATCH', '/b', { enabled: false }]]);
});

test('a refusal says what to do, and keeps what was typed', async () => {
  for (const [kind, error, says] of [
    ['qbittorrent', 'login_refused', /didn’t accept this username and password.*blocks Yata/],
    ['qbittorrent', 'login_blocked', /blocked Yata’s address/],
    ['qbittorrent', 'key_refused', /API key.*5\.2/],
    ['qbittorrent', 'address_refused', /Server domains/],
    ['qbittorrent', 'proxy_login', /direct address/],
    ['qbittorrent', 'connection_error', /Web UI switched on/],
    ['qbittorrent', 'password_needed', /different address.*password/],
    ['deluge', 'http_400', /HTTP 400\. Is it the address of Deluge\?/],
    ['deluge', 'login_refused', /Deluge didn’t accept this password/],
    ['deluge', 'daemon_offline', /daemon.*Is deluged running/],
    ['deluge', 'daemon_not_chosen', /Connection Manager/],
    ['deluge', 'redirected', /another one/],
    // qui answers 401 to a key it doesn't know, 403 to one without a permission.
    ['qui', 'http_401', /didn’t accept this API key/],
    ['qui', 'http_403', /Instances and Torrents at read/],
    ['qui', 'no_instances', /no instance switched on/],
    ['qui', 'password_needed', /API key again/],
    ['qui', 'connection_error', /Is qui running/],
  ] as const) {
    await open(client('a', { kind }));
    press('a', 'editClient');
    await pause(5);
    server.answer = r => r.method === 'PATCH' ? { status: 502, body: { error } } : undefined;
    field('a', 'url').value = 'http://192.0.2.1:8080';
    field('a', 'password').value = 'typed';
    await clients.connect('a');
    assert.match(status('a'), says);
    assert.equal(field('a', 'password').value, 'typed');
    assert.equal(bars, 0);
    server.answer = () => undefined;
  }
});

test('no answer from Yata doesn’t read as one from the client', async () => {
  await open();
  document.getElementById('s-clients-add')!.click();
  field('+', 'url').value = 'http://192.0.2.1:7476';
  server.answer = () => { throw new Error('offline'); };
  await clients.connect('+');
  assert.match(status('+'), /Yata didn’t answer.*Reload/);
});

test('an answer about the old connection doesn’t overwrite the new one', async () => {
  let let_go = () => {};
  const held = new Promise<void>(r => { let_go = r; });
  await open(client('a'));
  server.answer = async r => { if (!r.path.endsWith('/stats')) return undefined; await held; return { body: { error: 'connection_error' } }; };
  press('a', 'editClient'); // looks again
  await clients.connect('a');
  let_go();
  await pause(10);
  assert.match(status('a'), /Connected to qBittorrent/);
});

test('nor does its list of instances', async () => {
  let let_go = () => {};
  const held = new Promise<void>(r => { let_go = r; });
  await open(qui('q', [1]));
  let first = true;
  server.answer = async r => {
    if (!r.path.endsWith('/instances') || !first) return undefined;
    first = false;
    await held;
    return { body: [{ id: 1, name: 'The old one’s', connected: true, host: '' }] };
  };
  press('q', 'editClient');
  await clients.connect('q');
  let_go();
  await pause(10);
  assert.equal(state.quiInstances.get('q')![0].name, 'Home');
});

// ── A backup ────────────────────────────────────────────────────────────────

const role = (id: string) => document.getElementById(`client-${id}-role`) as HTMLSelectElement | null;
const roles = (id: string) => [...role(id)?.options ?? []].map(o => `${o.value}=${o.textContent}`).join(', ');
const pair = (id: string) => card(id)!.querySelector('.client-pair')!.textContent!.trim();
const choose = (id: string, source: string) => { role(id)!.value = source; role(id)!.dispatchEvent(new Event('change', { bubbles: true })); };

test('what a client can be the backup for', async () => {
  await open(client('a'), client('b'), client('d', { kind: 'deluge' }), qui('q', [1, 9]));
  for (const [id, offered] of [
    ['a', '=Count with the others, b=Backup for b, q/1=Backup for Home (in q), q/9=Backup for Instance 9 (in q)'],
    ['d', ''], ['q', ''],
  ]) {
    press(id, 'editClient');
    assert.equal(roles(id), offered, id);
  }
  // One that is taken, or itself a backup, isn't offered; nor has one with a backup a choice.
  await open(client('a'), client('b', { backup_for: 'q/1' }), client('c'), qui('q', [1, 2]));
  press('a', 'editClient');
  assert.equal(roles('a'), '=Count with the others, c=Backup for c, q/2=Backup for VPS (in q)');
  await open(client('a'), client('b', { backup_for: 'a' }), qui('q', [1]));
  press('a', 'editClient');
  assert.equal(roles('a'), '');
  press('b', 'editClient');
  assert.equal(role('b')!.value, 'a');
  // The one it has stays among them when its instance is no longer chosen.
  await open(client('b', { backup_for: 'q/2' }), qui('q', [1]));
  press('b', 'editClient');
  assert.equal(role('b')!.value, 'q/2');
  assert.match(pair('b'), /Backup for VPS \(in q\), which isn.t read, so this one counts/);
});

test('choosing what it is the backup for', async () => {
  await open(client('a'), qui('q', [1]));
  press('a', 'editClient');
  choose('a', 'q/1');
  await until(() => pair('a') === 'Backup for Home (in q)', 'the card to say so');
  assert.deepEqual(changed(), [['PATCH', '/a', { backup_for: 'q/1' }]]);
  server.answer = r => r.method === 'PATCH' ? { status: 400, body: { error: 'no' } } : undefined;
  choose('a', '');
  await until(() => toasts.length === 1, 'the refusal');
  assert.equal(role('a')!.value, 'q/1');
});

test('one that turns out to be the same as another can be made its backup', async () => {
  await open(client('a'), client('b', { backup_for: 'a' }), client('d', { kind: 'deluge' }), client('off', { enabled: false }), client('c'));
  server.answer = r => r.path === '/api/clients/c/same' ? { body: { same_as: 'made/1' } } : undefined;
  document.getElementById('s-clients-add')!.click();
  field('+', 'url').value = 'http://192.0.2.1:7476';
  press('+', 'connectClient');
  await until(() => pair('c') !== '', 'the offer');
  assert.deepEqual(sent.filter(r => r.path.endsWith('/same')).map(r => r.path), ['/api/clients/c/same'], 'a has a backup, b is one, d is no qBittorrent');
  assert.match(pair('c'), /the same qBittorrent as Home \(in qui\), so it counts once/);
  press('c', 'makeBackup');
  await until(() => pair('c') === 'Backup for Home (in qui)', 'the change');
  assert.deepEqual(changed().at(-1), ['PATCH', '/c', { backup_for: 'made/1' }]);
});

test('Edit looks for the same client too, and only where there could be one', async () => {
  await open(client('a'));
  press('a', 'editClient');
  await pause(10);
  assert.deepEqual(sent.map(r => r.path), ['/api/clients/a/stats']);
  await open(client('a'), client('b'));
  server.answer = r => r.path.endsWith('/same') ? { body: { same_as: 'b' } } : undefined;
  press('a', 'editClient');
  await until(() => /the same qBittorrent as b/.test(pair('a')), 'the offer');
  choose('a', 'b');
  await until(() => pair('a') === 'Backup for b', 'the change');
});

test('deleting a client says what becomes of its backup', async () => {
  await open(client('a', { backup_for: 'q/1' }), client('b'), qui('q', [1]));
  press('b', 'askDeleteClient');
  press('b', 'deleteClient');
  await until(() => !card('b'), 'b to go');
  assert.deepEqual(toasts, []);
  press('q', 'askDeleteClient');
  press('q', 'deleteClient');
  await until(() => toasts.length === 1, 'the word');
  assert.match(toasts[0], /^a was its backup/);
  assert.equal(pair('a'), '');
});

test('settings asked for before a change don’t undo it on the page', async () => {
  await open(client('a'));
  const before = state.clientChanges, late = structuredClone(state.appSettings);
  press('a', 'toggleClient');
  await until(() => !state.appSettings.torrent_clients[0].enabled, 'the change');
  state.setAppSettingsAsOf(before, { ...late, refresh_interval_minutes: 7 } as AppSettings);
  assert.equal(state.appSettings.torrent_clients[0].enabled, false);
  assert.equal(state.appSettings.refresh_interval_minutes, 7);
  state.setAppSettingsAsOf(state.clientChanges, late);
  assert.equal(state.appSettings.torrent_clients[0].enabled, true, 'asked for since: another tab’s');
});

// ── The bars ────────────────────────────────────────────────────────────────

test('which bars show, and their names', async () => {
  const { barsOf } = await import('../src/components/qui.ts');
  const names = (...torrent_clients: TorrentClient[]) =>
    barsOf({ torrent_clients } as AppSettings, new Map([['q', INSTANCES]])).map(b => `${b.source}=${b.name}`).join(', ');
  assert.equal(names(), '');
  assert.equal(names(client('a'), client('b', { kind: 'deluge', name: 'Music' })), 'a=a, b=Music');
  assert.equal(names(client('a', { bar: false }), client('b', { enabled: false })), '');
  assert.equal(names(qui('q', [2, 9]), client('a')), 'q/2=VPS, q/9=Instance 9, a=a');
  assert.equal(names(qui('q', [1]), qui('r', [1])), 'q/1=q · Home, r/1=r · Instance 1');
  assert.equal(names(qui('q', [1]), qui('r', [1], { bar: false })), 'q/1=Home', 'nothing to tell it from');
  assert.equal(names(qui('constructor', [1])), 'constructor/1=Instance 1');
  assert.equal(names(qui('q', [1], { bar: false }), client('a', { backup_for: 'q/1' })), 'a=a · in place of Home');
  assert.equal(names(qui('r', [1], { bar: false }), client('a', { backup_for: 'r/1' })), 'a=a · in place of r', 'its names aren’t known');
});

test('each bar gets its own numbers, and a hidden one asks for none', async () => {
  const { renderQuiBars, refreshQuiStats } = await import('../src/components/qui.ts');
  server.answer = r => r.path === '/api/clients/a/stats'
    ? { body: { connection_status: 'connected', seeding: 12, free_space_on_disk: null, unregistered: null, global_ratio: '-' } }
    : { body: { connection_status: 'connected', seeding: Number(r.path.at(-1)), free_space_on_disk: 1024 } };
  const settings = { torrent_clients: [qui('q', [3, 4]), client('a'), client('hidden', { bar: false })] } as AppSettings;
  sent.length = 0;
  renderQuiBars(settings, new Map());
  await refreshQuiStats(settings);
  const cell = (id: string, cls: string) => document.querySelector(`#qui-bars-grid [data-inst-id="${id}"] ${cls}`)!.textContent;
  assert.deepEqual(['q/3', 'q/4', 'a'].map(id => cell(id, '.qi-seeding')), ['3', '4', '12']);
  assert.equal(cell('a', '.qi-free-space'), '—');
  assert.equal(cell('a', '.qi-global-ratio'), '—');
  assert.deepEqual(sent.map(r => r.path), ['/api/clients/q/stats?instance=3', '/api/clients/q/stats?instance=4', '/api/clients/a/stats']);
  renderQuiBars({ torrent_clients: [] as TorrentClient[] } as AppSettings, new Map());
  assert.equal(document.getElementById('qui-bars-grid')!.style.display, 'none');
});

test('the bar of a backup shows only while it stands in', async () => {
  const { renderQuiBars, refreshQuiStats } = await import('../src/components/qui.ts');
  let down = false;
  server.answer = r => r.path.startsWith('/api/clients/q/') && down ? { body: { error: 'connection_error' } } : undefined;
  const shows = async (...torrent_clients: TorrentClient[]) => {
    const settings = { torrent_clients } as AppSettings;
    sent.length = 0;
    await refreshQuiStats(settings);
    return [...document.querySelectorAll<HTMLElement>('#qui-bars-grid .qui-inst-bar')]
      .filter(b => b.style.display !== 'none').map(b => b.querySelector('.qui-bar-label')!.textContent!.trim());
  };
  const both = [qui('q', [1]), client('a', { backup_for: 'q/1' })];
  const draw = (...torrent_clients: TorrentClient[]) => renderQuiBars({ torrent_clients } as AppSettings, new Map([['q', INSTANCES]]));
  draw(...both);
  assert.deepEqual(await shows(...both), ['Home']);
  assert.deepEqual(sent.map(r => r.path), ['/api/clients/q/stats?instance=1'], 'the backup isn’t asked');
  down = true;
  assert.deepEqual(await shows(...both), ['Home', 'a · in place of Home']);
  assert.equal(sent.length, 2, 'each once');
  draw(...both); // again, before the next answers
  assert.equal(document.querySelector<HTMLElement>('#qui-bars-grid [data-inst-id="a"]')!.style.display, '');
  // Its own bar follows from the other's client, also when that has no bar.
  const alone = [qui('q', [1], { bar: false }), both[1]];
  draw(...alone);
  assert.deepEqual(await shows(...alone), ['a · in place of Home']);
  down = false;
  assert.deepEqual(await shows(...alone), []);
  assert.ok(!shown('qui-bars-grid'));
  // No answer from Yata says nothing about either.
  server.answer = () => ({ status: 500, body: { error: 'failed' } });
  assert.deepEqual(await shows(...alone), []);
  // With nothing to stand in for it is a client like any other.
  server.answer = () => undefined;
  for (const q of [qui('q', [1], { enabled: false }), qui('q', [2], { bar: false })]) {
    draw(q, both[1]);
    assert.deepEqual(await shows(q, both[1]), ['a']);
  }
});

/** A bar on its own, and what it shows for an answer. */
async function bar() {
  const { buildQuiBarHTML, updateQuiBar } = await import('../src/components/qui.ts');
  const box = document.createElement('div');
  box.innerHTML = buildQuiBarHTML('deluge', 'Deluge');
  const el = box.querySelector('.qui-inst-bar')!;
  return { box, show: (data: Record<string, unknown>) => updateQuiBar(el, data) };
}

test('the bar’s dot follows every change, not only the first', async () => {
  const { box, show } = await bar();
  const dot = box.querySelector('.sdot')!;
  const seen = [{ connection_status: 'connected' }, { error: 'daemon_offline' }, { connection_status: 'connected' }, { connection_status: 'firewalled' }, { connection_status: 'disconnected' }]
    .map(data => { show(data); return ['green', 'red', 'amber'].filter(c => dot.classList.contains(c)).join(); });
  assert.deepEqual(seen, ['green', 'red', 'green', 'amber', 'amber']);
});

test('the bar names a refused key instead of qui’s status code', async () => {
  const { box, show } = await bar();
  const label = (error: string) => { show({ error }); return box.querySelector('.qi-conn-label')!.textContent; };
  assert.deepEqual(['http_403', 'http_401', 'connection_error', ''].map(label), ['API key lacks a permission', 'API key not accepted', 'Not reachable', '—']);
});

test('queued torrents have a number of their own where there are any', async () => {
  const { box, show } = await bar();
  const pill = box.querySelector<HTMLElement>('.qi-queued-pill')!;
  const queued = (data: Record<string, unknown>) => { show(data); return pill.style.display === 'none' ? '' : box.querySelector('.qi-queued')!.textContent; };
  assert.equal(queued({ queued: 495 }), '495');
  assert.equal(queued({ queued: 0 }), '');
  assert.equal(queued({}), '', 'qui has no such number');
  queued({ queued: 3 });
  assert.equal(queued({ error: 'daemon_offline' }), '');
});
