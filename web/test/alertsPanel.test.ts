// Run with `npm test` in web/.
// "Clear all" in the notification centre: it asks first, away from where it was
// clicked, and deletes only what the list had.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage, until } from './page.ts';

const alert = (id: number) => ({
  id, at: id, rule_id: `r${id}`, rule_name: `Rule ${id}`, tracker_id: id % 2 ? 't1' : '', tracker_name: id % 2 ? 'Alice' : '',
  title: `Yata alert: Rule ${id}`, body: 'Body.', read_at: 0,
});
const server = { alerts: [] as ReturnType<typeof alert>[], fails: false };
const { document, sent } = openPage(r => {
  const url = new URL(r.path, 'http://x');
  if (url.pathname !== '/api/alerts') return undefined;
  const matches = (a: ReturnType<typeof alert>) => a.title.includes(url.searchParams.get('q') ?? '')
    && (!url.searchParams.get('tracker') || a.tracker_id === url.searchParams.get('tracker'));
  if (r.method === 'DELETE') {
    if (server.fails) return { status: 500 };
    server.alerts = server.alerts.filter(a => !matches(a) || a.id > Number(url.searchParams.get('newest')));
    return { body: { unread: server.alerts.length } };
  }
  const alerts = server.alerts.filter(matches).sort((a, b) => b.id - a.id);
  return { body: { alerts: alerts.slice(0, Number(url.searchParams.get('limit'))), total: alerts.length, unread: server.alerts.length,
    sources: [{ tracker_id: '', tracker_name: '' }, { tracker_id: 't1', tracker_name: 'Alice' }] } };
});
const { closeAlertsPanel, initAlertsPanel } = await import('../src/components/alertsPanel.ts');
initAlertsPanel();

const $ = (id: string) => document.getElementById(id)!;
const foot = () => $('alerts-foot').textContent!.replace(/\s+/g, ' ').trim();
const press = (what: string) => {
  const b = $('alerts-foot').querySelector<HTMLElement>(`[data-clear-all="${what}"]`);
  assert.ok(b, `${what} in: ${foot()}`);
  b!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
};
const deletes = () => sent.filter(r => r.method === 'DELETE').map(r => r.path);
const type = (id: string, value: string, event: string) => {
  ($(id) as HTMLInputElement).value = value;
  $(id).dispatchEvent(new Event(event, { bubbles: true }));
};

beforeEach(async () => {
  closeAlertsPanel();
  type('alerts-search', '', 'input');
  type('alerts-filter', '', 'change');
  server.alerts = Array.from({ length: 30 }, (_, i) => alert(i + 1));
  server.fails = false;
  $('alerts-btn').click();
  await until(() => $('alerts-list').textContent!.includes('Rule 30') && foot() === 'Clear all…', 'the list');
  await new Promise(done => setTimeout(done, 250)); // the search box's own delay
  sent.length = 0;
});

test('it asks first, and Cancel or closing the panel deletes nothing', () => {
  press('ask');
  assert.equal($('alerts-panel').hidden, false);
  assert.match(foot(), /^Delete 30 alerts\? This can’t be undone\./);
  assert.equal((document.activeElement as HTMLElement).dataset['clearAll'], 'cancel');
  press('cancel');
  assert.equal(foot(), 'Clear all…');
  press('ask');
  $('alerts-btn').click();
  $('alerts-btn').click();
  assert.equal(foot(), 'Clear all…');
  assert.deepEqual(deletes(), []);
});

test('every alert goes, older pages too, but not one that came since', async () => {
  press('ask');
  server.alerts.push(alert(31));
  press('delete');
  await until(() => $('alerts-list').textContent!.includes('Rule 31'), 'the new alert');
  assert.deepEqual(deletes(), ['/api/alerts?q=&tracker=&newest=30']);
  assert.deepEqual(server.alerts.map(a => a.id), [31]);
  assert.equal($('alerts-count').textContent, '1');
  assert.equal($('alerts-panel').hidden, false);
});

test('with a source chosen it clears only that, then shows the rest', async () => {
  press('ask');
  type('alerts-filter', 't1', 'change');
  await until(() => foot() === 'Clear matching…', 'the filtered list');
  press('ask');
  assert.match(foot(), /^Delete 15 matching alerts\?/);
  press('delete');
  await until(() => foot() === 'Clear all…', 'the rest');
  assert.equal($('alerts-list').querySelectorAll('.alert-row').length, 15);
  assert.deepEqual(server.alerts.map(a => a.tracker_id).filter(Boolean), []);
});

test('a failure is said, and can be tried again', async () => {
  server.fails = true;
  press('ask');
  press('delete');
  await until(() => foot().startsWith('That didn’t work.'), 'the message');
  assert.equal(server.alerts.length, 30);
  server.fails = false;
  press('delete');
  await until(() => $('alerts-foot').hidden, 'nothing left, so no button');
  assert.equal(server.alerts.length, 0);
});
