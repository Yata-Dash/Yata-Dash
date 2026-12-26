// Run with `npm test` in web/.
// The update dialog on the real page, against a stand-in for /api/updates.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import type { DefinitionChanges, UpdateStatus } from '../src/types';
import { openPage, until } from './page.ts';

const at = { status: {} as UpdateStatus, afterCheck: {} as UpdateStatus, applied: {} as { status?: number; body?: unknown } };
const page = openPage(r => {
  if (r.path === '/api/updates') return { body: at.status };
  if (r.path === '/api/updates/check') return { body: at.afterCheck };
  if (r.path === '/api/updates/definitions') return at.applied;
  if (r.path.startsWith('/api/alerts')) {
    return { body: { alerts: [
      { id: 2, at: 1, rule_id: 'yata_update', rule_name: 'Yata update', tracker_id: '', tracker_name: '', title: 'Yata Beta-20990102 is available', body: 'You are on Beta-20990101.', url: 'https://example.com/releases', read_at: 0 },
      { id: 3, at: 1, rule_id: 'yata_definitions', rule_name: 'Definitions update', tracker_id: '', tracker_name: '', title: 'Tracker definitions of 2099-01-05 are available', body: 'Changes: 1 new.', url: '', read_at: 0 },
      { id: 1, at: 1, rule_id: 'other', rule_name: 'Other', tracker_id: '', tracker_name: '', title: 'Other', body: 'Elsewhere.', url: 'https://example.com/other', read_at: 0 },
    ], sources: [], total: 3, unread: 3 } };
  }
  return undefined;
});
const dialog = await import('../src/components/updateDialog.ts');
const { initAlertsPanel } = await import('../src/components/alertsPanel.ts');

const none = { current: '1', latest: '1', update_available: false };
const status = (install: Partial<UpdateStatus['install']>, more: Partial<UpdateStatus> = {}): UpdateStatus => ({
  app: { current: 'Beta-20990101', latest: 'Beta-20990102', update_available: true }, defs: none, pathways: none,
  checked_at: 1, install: { kind: 'release', os: 'linux', ...install },
  releases: [{ version: 'Beta-20990102', notes: '- **Second**' }, { version: 'Beta-20990101b', notes: '- First' }],
  ...more,
});
const modal = () => page.document.getElementById('update-modal')!;
const text = () => modal().textContent!.replace(/\s+/g, ' ');

beforeEach(() => { dialog.closeUpdateDialog(); page.sent.length = 0; });

test('what is new, the newest release open, and nothing asked of GitHub', async () => {
  at.status = status({});
  await dialog.openUpdateDialog();
  assert.ok(modal().classList.contains('open'));
  assert.match(text(), /Yata Beta-20990102 is available/);
  assert.match(text(), /You have Beta-20990101\./);
  const releases = [...modal().querySelectorAll('details')];
  assert.deepEqual(releases.map(d => [d.querySelector('summary')!.textContent, d.hasAttribute('open')]),
    [['Beta-20990102', true], ['Beta-20990101b', false]]);
  assert.equal(releases[0].querySelector('strong')!.textContent, 'Second');
  assert.match(text(), /backups\/before-Beta-20990102/);
  assert.deepEqual(page.sent.map(r => r.path), ['/api/updates']);
});

test('the button in Settings opens it, and its × closes it', async () => {
  at.status = status({});
  page.document.getElementById('s-update-open')!.click();
  await until(() => modal().classList.contains('open'), 'the dialog');
  modal().querySelector<HTMLElement>('.modal-close')!.click();
  assert.ok(!modal().classList.contains('open'));
});

test('the steps fit the install', () => {
  const steps = (s: UpdateStatus) => dialog.updateSteps(s);
  const docker = steps(status({ kind: 'docker' }));
  assert.match(docker, /docker compose pull\ndocker compose up -d/);
  assert.match(docker, /<code>Beta-20990102<\/code>/);

  assert.match(steps(status({ kind: 'source' })), /git pull\nmake build/);
  assert.match(steps(status({ kind: 'source', os: 'windows' })), /git pull\n\.\\build\.ps1/);

  const zip = 'https://github.com/Yata-Dash/Yata-Dash/releases/download/Beta-20990102/yata-Beta-20990102-linux-amd64.zip';
  const release = steps(status({ download: zip }));
  assert.ok(release.includes(`href="${zip}"`) && release.includes('>yata-Beta-20990102-linux-amd64.zip</a>'));
  assert.match(release, /delete the <code>defs<\/code> folder/);
  // No zip for this machine: the page that has them all.
  assert.match(steps(status({})), /the zip for your system from <a [^>]*href="https:\/\/github\.com\/Yata-Dash\/Yata-Dash\/releases"/);
  for (const s of [docker, release]) assert.doesNotMatch(s, /git pull/);
});

test('notes that could not be read point to GitHub', async () => {
  at.status = status({}, { releases: undefined });
  await dialog.openUpdateDialog();
  assert.match(text(), /release notes couldn't be loaded/);
  assert.match(text(), /Stop Yata/);
});

test('from an alert after a restart, it offers the check', async () => {
  at.status = status({}, { app: { current: 'Beta-20990101', update_available: false }, checked_at: undefined, releases: undefined });
  at.afterCheck = status({ kind: 'docker' });
  await dialog.openUpdateDialog();
  assert.match(text(), /hasn't checked for a newer version since it started/);
  modal().querySelector<HTMLButtonElement>('.modal-body button')!.click();
  await until(() => /Yata Beta-20990102 is available/.test(text()), 'the newer version');
  assert.deepEqual(page.sent.map(r => `${r.method} ${r.path}`), ['GET /api/updates', 'POST /api/updates/check']);
});

test('from an alert after updating, it says so', async () => {
  at.status = status({}, { app: { current: 'Beta-20990102', latest: 'Beta-20990102', update_available: false }, releases: undefined });
  await dialog.openUpdateDialog();
  assert.match(text(), /You have Beta-20990102, the newest version\./);
  assert.doesNotMatch(text(), /How to update/);
});

test('the update alerts open the dialog; other alerts keep their link', async () => {
  at.status = status({});
  initAlertsPanel();
  page.document.getElementById('alerts-btn')!.click();
  await until(() => page.document.querySelectorAll('.alert-row').length === 3, 'the alerts');
  const [update, defs, other] = page.document.querySelectorAll('.alert-row');
  assert.equal(defs.querySelector('[data-update]')!.textContent, 'See what changes');
  assert.ok(!update.querySelector('a'), 'the update alert still links to GitHub');
  assert.equal(other.querySelector('a')!.getAttribute('href'), 'https://example.com/other');
  update.querySelector<HTMLElement>('[data-update]')!.click();
  await until(() => modal().classList.contains('open'), 'the dialog');
  assert.equal(page.document.getElementById('alerts-panel')!.hidden, true);
});

const current = { app: { current: 'Beta-20990102', latest: 'Beta-20990102', update_available: false }, releases: undefined };
const definitions = (changes: DefinitionChanges, available = true) => ({ definitions: { update_available: available, published: 1, changes } });
const everything: DefinitionChanges = {
  trackers: [
    { name: 'Alpha', change: 'added' }, { name: 'Beta<b>', change: 'changed' },
    { name: 'Gamma', change: 'changed' }, { name: 'Delta', change: 'removed' },
  ],
  types: ['Soft'], opt_outs: ['Epsilon'], opted_in: ['Zeta'], pathways: true, kept: ['Mine'], held: ['Later', 'Much later'], needed: ['Old soft'],
};

test('new definitions: what changes, and where a key goes', async () => {
  const found = definitions(everything).definitions;
  at.status = status({}, { ...current, definitions: { ...found, moved_keys: [{ tracker: 'My <b>', address: 'https://new.example' }] } });
  await dialog.openUpdateDialog();
  assert.match(text(), /New tracker definitions/);
  const items = [...modal().querySelectorAll('li')].map(li => li.textContent!.trim());
  assert.deepEqual(items, [
    'New: Alpha', 'Changed: Beta<b>, Gamma', 'Removed: Delta', 'Asked not to be supported: Epsilon',
    'Supported again: Zeta', 'Platforms changed: Soft', 'Newer invite pathways',
  ]);
  assert.match(text(), /After this update, your key or cookie for My <b> is sent to https:\/\/new\.example\./);
  assert.match(text(), /your own version of Mine/);
  assert.match(text(), /need a newer Yata, so they stay as they are: Later, Much later\./);
  assert.match(text(), /only works with these as they are, so they stay: Old soft\./);
  assert.doesNotMatch(text(), /How to update|What's new/);
  assert.deepEqual(page.sent.map(r => r.path), ['/api/updates'], 'nothing is updated by looking');
});

test('Update definitions uses them, tells the page and closes', async () => {
  at.status = status({}, { ...current, ...definitions({ trackers: [{ name: 'Alpha', change: 'added' }] }) });
  at.applied = { body: status({}, { ...current, ...definitions({}, false) }) };
  const told: UpdateStatus[] = [];
  dialog.whenDefinitionsUpdate(s => told.push(s));
  await dialog.openUpdateDialog();
  modal().querySelector<HTMLButtonElement>('.modal-body button')!.click();
  await until(() => !modal().classList.contains('open'), 'the dialog to close');
  assert.deepEqual(page.sent.map(r => `${r.method} ${r.path}`), ['GET /api/updates', 'POST /api/updates/definitions']);
  assert.deepEqual(page.sent[1].body, { published: 1 });
  assert.equal(told.length, 1);
  assert.equal(told[0].definitions!.update_available, false);
});

test('definitions that could not be updated leave the button', async () => {
  at.status = status({}, { ...current, ...definitions({ pathways: true }) });
  at.applied = { status: 500, body: { error: 'disk full' } };
  const told: UpdateStatus[] = [];
  dialog.whenDefinitionsUpdate(s => told.push(s));
  await dialog.openUpdateDialog();
  const btn = modal().querySelector<HTMLButtonElement>('.modal-body button')!;
  btn.click();
  assert.ok(btn.disabled, 'a second click could go out');
  await until(() => !btn.disabled, 'the button again');
  assert.equal(btn.textContent, 'Update definitions');
  assert.match(page.document.body.textContent!, /not updated: disk full/);
  assert.equal(told.length, 0);
});

test('others found since are shown before they are used', async () => {
  at.status = status({}, { ...current, ...definitions({ trackers: [{ name: 'Alpha', change: 'added' }] }) });
  at.applied = { status: 409, body: { error: 'changed_since' } };
  await dialog.openUpdateDialog();
  const later = definitions({ trackers: [{ name: 'Alpha', change: 'added' }, { name: 'Beta', change: 'removed' }] });
  at.status = status({}, { ...current, definitions: { ...later.definitions, published: 2 } });
  modal().querySelector<HTMLButtonElement>('.modal-body button')!.click();
  await until(() => /Removed: Beta/.test(text()), 'the changes of the later ones');
  assert.match(page.document.body.textContent!, /Newer definitions were found since/);
  const btn = modal().querySelector<HTMLButtonElement>('.modal-body button')!;
  assert.ok(!btn.disabled);
  assert.equal(btn.dataset['published'], '2');
});

test('a newer Yata and new definitions: both, and the first stays after the second', async () => {
  at.status = status({ kind: 'docker' }, definitions({ trackers: [{ name: 'Alpha', change: 'added' }] }));
  at.applied = { body: status({ kind: 'docker' }, definitions({}, false)) };
  dialog.whenDefinitionsUpdate(() => {});
  await dialog.openUpdateDialog();
  assert.match(text(), /How to update.*These you can have now, without updating Yata.*New: Alpha.*What's new/);
  modal().querySelector<HTMLButtonElement>('.modal-body button')!.click();
  await until(() => !/New: Alpha/.test(text()), 'the definitions to go');
  assert.ok(modal().classList.contains('open'));
  assert.match(text(), /How to update/);
});

test('Settings says what a check found about the definitions', async () => {
  const { renderUpdateStatus } = await import('../src/components/settingsPage.ts');
  const badge = () => page.document.getElementById('s-ver-defs-badge')!.textContent;
  const open = page.document.getElementById('s-update-open')!;
  const show = (more: Partial<UpdateStatus>) => renderUpdateStatus(status({}, { ...current, ...more }), true);

  show({ defs: { current: '2099-01-01', latest: '2099-01-05', update_available: true }, ...definitions({ trackers: [{ name: 'Alpha', change: 'added' }] }) });
  assert.deepEqual([badge(), open.hidden, open.textContent], ['update available → 2099-01-05', false, 'See the new definitions']);
  // Kept on one line, so that the date doesn't break at a hyphen.
  assert.equal(page.document.querySelector('#s-ver-defs-badge .ver-to')!.textContent, '→ 2099-01-05');
  show({ defs: { current: '2099-01-05', latest: '2099-01-05', update_available: true }, ...definitions({ trackers: [{ name: 'Alpha', change: 'added' }] }) });
  assert.equal(badge(), 'update available');
  show({ defs: { current: '2099-01-05', latest: '2099-01-05', update_available: false }, ...definitions({ held: ['Later'] }, false) });
  assert.deepEqual([badge(), open.hidden], ['up to date; 1 needs a newer Yata', true]);
  show({ definitions: { update_available: false, changes: {}, error: "it isn't signed with a key this Yata trusts" } });
  assert.match(page.document.getElementById('s-update-status')!.textContent!, /weren't used: it isn't signed/);
  renderUpdateStatus(status({}), true);
  assert.deepEqual([open.hidden, open.textContent], [false, 'What’s new and how to update']);
});
