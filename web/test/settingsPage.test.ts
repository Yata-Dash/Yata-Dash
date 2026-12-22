// Run with `npm test` in web/.
// The Settings page as a user works it: the real form and its real handlers,
// against a stand-in for PATCH /api/settings.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import type { AppSettings } from '../src/types';
import { openPage, until } from './page.ts';

/** The stored settings, what saves are refused with, and how slow the next one is. */
const server = { settings: {} as AppSettings, refuse: '', slow: 0 };
const page = openPage(async r => {
  if (r.path === '/api/qui/instances') return { body: [{ id: 1, name: 'Alice', connected: true, host: 'qui.example.com' }, { id: 2, name: 'Bob', connected: true, host: 'qui.example.com' }] };
  if (r.path === '/api/themes') return { body: [{ id: 'default', name: 'Default' }, { id: 'paper', name: 'Paper' }] };
  if (r.method !== 'PATCH' || r.path !== '/api/settings') return undefined;
  const wait = server.slow;
  server.slow = 0;
  if (wait) await new Promise(done => setTimeout(done, wait));
  if (server.refuse) return { status: 400, body: { error: server.refuse } };
  const { allowed_hosts_add: add = [], allowed_hosts_remove: gone = [], expected: _, ...changes } = r.body;
  const hosts = (server.settings.allowed_hosts ?? []).filter((h: string) => !gone.includes(h));
  Object.assign(server.settings, changes, { allowed_hosts: [...new Set([...hosts, ...add])] });
  return { body: server.settings };
});
const state = await import('../src/state.ts');
const settingsPage = await import('../src/components/settingsPage.ts');
const { flipSwitch } = await import('../src/utils/controls.ts');

const defaults = structuredClone(state.appSettings);
const toasts: string[] = [];
const applied: number[][] = [];
const nothing = () => {};
const later = async () => {};
const deps = {
  loadSettings: async () => state.setAppSettings(structuredClone(server.settings)),
  toast: (msg: string) => { toasts.push(msg); },
  loadQUIInstances: later, refreshQuiStatsWrapper: later, renderQUIInstanceChecklist: later,
  renderQuiBarsWrapper: nothing, renderTable: nothing, renderGrid: nothing, applyQuiInstances: (ids: number[]) => { applied.push(ids); },
  applyFavicon: nothing, applyNameMode: nothing, applyQuiBarsVisible: nothing, applyStatSources: nothing,
  rescheduleTimers: nothing,
};

const field = (id: string) => page.document.getElementById(id) as HTMLInputElement;
const patches = () => page.sent.filter(r => r.method === 'PATCH').map(r => r.body);
const save = () => settingsPage.saveSettings(deps);

/** Open Settings with these stored. */
function open(stored: Partial<AppSettings> = {}): void {
  server.settings = { ...structuredClone(defaults), ...stored };
  state.setAppSettings(structuredClone(server.settings));
  settingsPage.openSettingsPage(state.appSettings, deps);
  page.sent.length = 0;
}
beforeEach(() => { server.refuse = ''; toasts.length = 0; });

// ── The form ────────────────────────────────────────────────────────────────

test('Save with nothing changed sends nothing', async () => {
  open();
  await save();
  assert.deepEqual(patches(), []);
  open({
    show_favicons: true, private_mode: true, show_target_etas: false, api_only_mode: true, backup_enabled: true,
    backup_keep: 9, size_units: 'binary', tracker_name_mode: 'abbr', refresh_interval_minutes: 45,
    qui_enabled_instances: [2, 1], qui_api_key: '••••••••', allowed_hosts: ['yata.example.com'],
  });
  await save();
  assert.deepEqual(patches(), []);
});

test("Save sends only what changed here, not another tab's setting back", async () => {
  open({ private_mode: false });
  server.settings.private_mode = true; // the other tab
  field('s-refresh-interval').value = '45';
  await save();
  assert.deepEqual(patches(), [{ refresh_interval_minutes: 45 }]);
  assert.equal(server.settings.private_mode, true);
  await save();
  assert.equal(patches().length, 1, 'nothing is left to send');
});

test('a toggle saved at once is not sent again by Save', async () => {
  open();
  field('s-trust-proxy').checked = true;
  await settingsPage.toggleTrustProxy();
  server.settings.trust_proxy_headers = false; // the other tab
  field('s-refresh-interval').value = '45';
  await save();
  assert.deepEqual(patches(), [{ trust_proxy_headers: true }, { refresh_interval_minutes: 45 }]);
});

test('a toggle that could not be saved goes back', async () => {
  open();
  server.refuse = 'no';
  field('s-trust-proxy').checked = true;
  await settingsPage.toggleTrustProxy();
  assert.equal(field('s-trust-proxy').checked, false);
  assert.match(toasts.join(), /Failed to save/);
});

test('every switch shows its stored setting', async () => {
  const flipAll = async () => {
    for (const el of page.document.querySelectorAll('#settings-page [role="switch"]')) flipSwitch(el);
    for (const id of ['s-update-auto', 's-trust-proxy', 's-auto-interval']) field(id).checked = !field(id).checked;
    await save();
    return Object.entries(patches().at(-1)).filter(([, v]) => typeof v === 'boolean');
  };
  // Connected: a client that isn't shows as off, whatever is stored.
  open({ qbittorrent_url: 'http://192.0.2.1:8080', deluge_url: 'http://192.0.2.1:8112' });
  const once = await flipAll();
  assert.ok(once.length >= 20, `only ${once.length} switches found`);
  open(server.settings);
  assert.deepEqual(await flipAll(), once.map(([k, v]) => [k, !v]));
});

test('qui instances drawn after the form opened are not a change until one is ticked', async () => {
  open({ qui_enabled_instances: [2, 1] });
  page.document.getElementById('s-qui-instance-list')!.innerHTML = [1, 2, 3]
    .map(id => `<input type="checkbox" class="qui-inst-toggle" value="${id}" ${id < 3 ? 'checked' : ''}>`).join('');
  await save();
  assert.deepEqual(patches(), []);
  page.document.querySelector<HTMLInputElement>('.qui-inst-toggle[value="3"]')!.checked = true;
  await save();
  assert.deepEqual(patches(), [{ qui_enabled_instances: [1, 2, 3] }]);
  page.document.getElementById('s-qui-instance-list')!.innerHTML = '';
});

test('ticking a qui instance applies the ticked ones at once', async () => {
  open({ qui_url: 'http://qui.example.com', qui_api_key: 'stored', qui_enabled_instances: [1] });
  const { renderQUIInstanceChecklist } = await import('../src/components/qui.ts');
  await renderQUIInstanceChecklist(state.appSettings);
  const bob = page.document.querySelector<HTMLInputElement>('.qui-inst-toggle[value="2"]')!;
  bob.checked = true;
  bob.dispatchEvent(new Event('change', { bubbles: true }));
  assert.deepEqual(applied.at(-1), [1, 2]);
  page.document.getElementById('s-qui-instance-list')!.innerHTML = '';
});

test('a typed qui key is sent with the address the page showed', async () => {
  open({ qui_url: 'http://qui.example.com' });
  field('s-qui-key').value = 'typed';
  await save();
  assert.deepEqual(patches(), [{ qui_api_key: 'typed', expected: { qui_url: 'http://qui.example.com' } }]);
});

// ── Switches and scrape fields ──────────────────────────────────────────────

settingsPage.wireSettingsControls();
const click = (id: string) => page.document.getElementById(id)!.click();
const on = (id: string) => page.document.getElementById(id)!.classList.contains('on');

test('no Settings switch has an inline handler: each one is wired from the code', () => {
  // The tracker panel, which also opens on this page, is wired apart from Settings.
  const switches = [...page.document.querySelectorAll<HTMLElement>('#settings-page .toggle-track')]
    .filter(el => !el.closest('#tracker-panel'));
  assert.ok(switches.length >= 20, `only ${switches.length} switches found`);
  for (const el of switches) {
    assert.ok(!el.getAttribute('onclick'), `${el.id} has an onclick`);
    assert.ok(el.hasAttribute('data-switch'), `${el.id} has no data-switch`);
  }
});

test('a switch flips, says so, and does what it does on the page', () => {
  open({ private_mode: false });
  click('s-private-track');
  assert.ok(on('s-private-track'));
  assert.equal(page.document.getElementById('s-private-track')!.getAttribute('aria-checked'), 'true');
  assert.ok(page.document.body.classList.contains('private-mode'));
  click('s-private-track');
  assert.ok(!on('s-private-track'));
  assert.ok(!page.document.body.classList.contains('private-mode'));
});

test('backups off locks their options; API only locks the scrape fields', () => {
  open({ backup_enabled: true, api_only_mode: false });
  assert.equal(field('s-backup-frequency').disabled, false);
  click('s-backup-track');
  assert.equal(field('s-backup-frequency').disabled, true);
  assert.equal(field('s-backup-keep').disabled, true);
  assert.equal(field('s-max-scrapes').disabled, false);
  click('s-api-only-track');
  assert.equal(field('s-max-scrapes').disabled, true);
  assert.equal(field('s-scrape-interval').disabled, true);
  click('s-api-only-track');
  assert.equal(field('s-max-scrapes').disabled, false);
});

test('the scrape interval shows red under 60 while typed, and is raised to 60 when left', () => {
  open({ api_only_mode: false, auto_interval: false });
  const el = field('s-scrape-interval');
  el.value = '30';
  el.dispatchEvent(new Event('input'));
  assert.ok(el.classList.contains('input-error'));
  el.dispatchEvent(new Event('change'));
  assert.equal(el.value, '60');
  assert.ok(!el.classList.contains('input-error'));
});

test('Auto spreads the daily cap over the day and locks the interval', () => {
  open({ api_only_mode: false, auto_interval: false, max_scrapes_per_day: 0 });
  field('s-max-scrapes').value = '6';
  field('s-auto-interval').checked = true;
  field('s-auto-interval').dispatchEvent(new Event('change'));
  assert.equal(field('s-scrape-interval').value, '240');
  assert.equal(field('s-scrape-interval').disabled, true);
  field('s-max-scrapes').value = '48';
  field('s-max-scrapes').dispatchEvent(new Event('input'));
  assert.equal(field('s-scrape-interval').value, '60');
});

// ── Hostnames ───────────────────────────────────────────────────────────────

const names = () => [...page.document.querySelectorAll<HTMLElement>('#s-host-list [data-host]')].map(e => e.dataset.host);
const remove = (name: string) =>
  page.document.querySelector<HTMLElement>(`#s-host-list [data-host="${name}"] [data-host-remove]`)!.click();
const add = (text: string) => { field('s-host-input').value = text; return settingsPage.addAllowedHost(); };

test("a hostname's × removes it", async () => {
  open({ allowed_hosts: ['yata.example.com', 'box.example.com'] });
  assert.deepEqual(names(), ['yata.example.com', 'box.example.com']);
  remove('yata.example.com');
  await until(() => names().length === 1, 'the name to go');
  assert.deepEqual(patches(), [{ allowed_hosts_remove: ['yata.example.com'] }]);
  assert.deepEqual(names(), ['box.example.com']);
});

test("adding a hostname keeps one added in another tab, and shows it", async () => {
  open({ allowed_hosts: ['yata.example.com'] });
  server.settings.allowed_hosts = ['yata.example.com', 'other.example.com'];
  await add('New.example.com');
  assert.deepEqual(patches(), [{ allowed_hosts_add: ['new.example.com'] }]);
  assert.deepEqual(names(), ['yata.example.com', 'other.example.com', 'new.example.com']);
  assert.equal(field('s-host-input').value, '');
});

test('a hostname removed and added straight back stays', async () => {
  open({ allowed_hosts: ['yata.example.com'] });
  server.slow = 50; // the removal, which the add must wait for
  remove('yata.example.com');
  await add('yata.example.com');
  await new Promise(r => setTimeout(r, 80)); // long enough for a removal that wasn't waited for
  assert.deepEqual(names(), ['yata.example.com']);
  assert.deepEqual(server.settings.allowed_hosts, ['yata.example.com']);
});

test('a refused hostname stays in the box, with the reason', async () => {
  open({ allowed_hosts: ['yata.example.com'] });
  server.refuse = 'that is not a hostname';
  await add('not/one');
  assert.equal(field('s-host-input').value, 'not/one');
  assert.deepEqual(names(), ['yata.example.com']);
  assert.deepEqual(toasts, ['that is not a hostname']);
});

test('a theme is picked by clicking it, and Save sends it', async () => {
  open();
  const paper = () => page.document.querySelector<HTMLElement>('.theme-option[data-theme-id="paper"]');
  await until(() => paper() !== null, 'the theme grid');
  paper()!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  assert.equal(paper()!.getAttribute('aria-pressed'), 'true');
  await save();
  assert.equal(patches().at(-1)?.theme, 'paper');
});

test('a torrent client that is switched off is folded away', () => {
  const shown = (id: string) => field(id).style.display !== 'none';
  const state3 = (id: string) => [field(`s-${id === 'qui' ? 'qui-bars' : `${id}-bar`}-track`).classList.contains('on'), shown(`s-${id}-options`), shown(`s-${id}-hidden`)];

  open({ qui_bars_visible: false, qui_enabled_instances: [1], qbittorrent_url: 'http://192.0.2.1:8080', deluge_url: '' });
  assert.deepEqual(state3('qui'), [false, false, true], 'qui is off, but still read');
  assert.deepEqual(state3('qbittorrent'), [true, true, false]);
  assert.deepEqual(state3('deluge'), [false, false, false], 'never connected: off, whatever is stored');

  field('s-deluge-bar-track').click();
  assert.deepEqual(state3('deluge'), [true, true, false], 'switching it on opens its form');
  field('s-qbittorrent-bar-track').click();
  assert.deepEqual(state3('qbittorrent'), [false, false, true]);
});
