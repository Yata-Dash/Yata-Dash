// Run with `npm test` in web/.
// The update dialog on the real page, against a stand-in for /api/updates.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import type { UpdateStatus } from '../src/types';
import { openPage, until } from './page.ts';

const at = { status: {} as UpdateStatus, afterCheck: {} as UpdateStatus };
const page = openPage(r => {
  if (r.path === '/api/updates') return { body: at.status };
  if (r.path === '/api/updates/check') return { body: at.afterCheck };
  if (r.path.startsWith('/api/alerts')) {
    return { body: { alerts: [
      { id: 2, at: 1, rule_id: 'yata_update', rule_name: 'Yata update', tracker_id: '', tracker_name: '', title: 'Yata Beta-20990102 is available', body: 'You are on Beta-20990101.', url: 'https://example.com/releases', read_at: 0 },
      { id: 1, at: 1, rule_id: 'other', rule_name: 'Other', tracker_id: '', tracker_name: '', title: 'Other', body: 'Elsewhere.', url: 'https://example.com/other', read_at: 0 },
    ], sources: [], total: 2, unread: 2 } };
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

test('the update alert opens the dialog; other alerts keep their link', async () => {
  at.status = status({});
  initAlertsPanel();
  page.document.getElementById('alerts-btn')!.click();
  await until(() => page.document.querySelectorAll('.alert-row').length === 2, 'the alerts');
  const [update, other] = page.document.querySelectorAll('.alert-row');
  assert.ok(!update.querySelector('a'), 'the update alert still links to GitHub');
  assert.equal(other.querySelector('a')!.getAttribute('href'), 'https://example.com/other');
  update.querySelector<HTMLElement>('[data-update]')!.click();
  await until(() => modal().classList.contains('open'), 'the dialog');
  assert.equal(page.document.getElementById('alerts-panel')!.hidden, true);
});
