// Run with `npm test` in web/.
// The dashboard's filters: which trackers the grid and the table show.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { HistoryPoint, ScrapeStatusMap, Tracker, TrackerStatsResponse } from '../src/types';
import { openPage } from './page.ts';

const page = openPage();

const state = await import('../src/state.ts');
const { keepFocus } = await import('../src/utils/controls.ts');
const f = await import('../src/utils/filters.ts');
const bar = await import('../src/views/filterBar.ts');
const grid = await import('../src/views/grid.ts');
const aggCards = await import('../src/views/aggCards.ts');
const { renderTable } = await import('../src/views/table.ts');

const doc = page.document;
const tracker = (id: string, extra: Partial<Tracker> = {}) =>
  ({ id, name: id, abbr: '', def_key: '', url: '', type: 'unit3d', type_label: 'UNIT3D', enabled: true, targets: {}, target_group: '', ...extra }) as Tracker;
const stats = (fields: Record<string, unknown>, extra: Partial<TrackerStatsResponse> = {}) =>
  ({ ok: true, fields: Object.fromEntries(Object.entries(fields).map(([k, value]) => [k, { value, source: 'api' }])), ...extra }) as unknown as TrackerStatsResponse;
const filter = (over: Partial<ReturnType<typeof f.emptyFilter>>) => ({ ...f.emptyFilter(), ...over });

// alpha is fine, beta can't be reached, gamma is disabled with what Yata last
// had, delta is entered by hand, eps has mail and an event on, zeta is disabled
// with nothing recorded.
const trackers = [
  tracker('alpha'),
  tracker('beta'),
  tracker('gamma', { enabled: false }),
  tracker('delta', { type: 'manual', type_label: 'Manual entry' }),
  tracker('eps', { type: 'gazelle_json', type_label: 'Gazelle (ajax.php)' }),
  tracker('zeta', { enabled: false }),
];
const cache: Record<string, TrackerStatsResponse> = {
  alpha: stats({ ratio: 2 }),
  beta: stats({ ratio: 1 }, { ok: false, error_kind: 'timeout' }),
  gamma: stats({ ratio: 3, username: 'alice' }, { ok: false, error_kind: 'disabled' }),
  delta: stats({ ratio: 5 }),
  eps: stats({ ratio: 1, unread_mail: true, active_event: 'Freeleech weekend' }),
  zeta: stats({}, { ok: false, error_kind: 'disabled' }),
};
const ids = (list: Tracker[]) => list.map(t => t.id);
const pick = (fl: ReturnType<typeof f.emptyFilter>, scrape: ScrapeStatusMap = {}) => ids(f.filterTrackers(trackers, cache, fl, scrape));

test('each tracker has one status', () => {
  // A disabled tracker has what Yata last had, or nothing.
  assert.deepEqual(trackers.map(t => f.trackerStatus(t, cache[t.id])), ['live', 'unreachable', 'live', 'nostats', 'live', 'nostats']);
  assert.equal(f.trackerStatus(tracker('new'), undefined), 'nostats');
  // Opted out: no stats while enabled, the stats kept once disabled. Shut down
  // counts as disabled either way.
  assert.equal(f.trackerStatus(tracker('kept', { opted_out: true }), cache['alpha']), 'nostats');
  for (const extra of [{ enabled: false, opted_out: true }, { enabled: false, retired: true }, { retired: true }]) {
    assert.equal(f.trackerStatus(tracker('kept', extra), cache['gamma']), 'live');
  }
  // A key, username or cookie missing: nothing was sent, so not unreachable.
  for (const kind of ['no_key', 'no_username', 'no_cookie', 'no_def']) {
    assert.equal(f.trackerStatus(tracker('unset'), stats({}, { ok: false, error_kind: kind })), 'nostats', kind);
  }
});

test('with no filter the dashboard shows every enabled tracker, as before', () => {
  assert.deepEqual(pick(f.emptyFilter()), ['alpha', 'beta', 'delta', 'eps']);
});

test('a disabled tracker shows only when Disabled is chosen, and the rest narrow those', () => {
  assert.deepEqual(pick(filter({ disabled: true })), ['gamma', 'zeta']);
  assert.deepEqual(pick(filter({ disabled: true, status: ['nostats'] })), ['zeta']);
  assert.deepEqual(pick(filter({ disabled: true, status: ['live'] })), ['gamma']);
  assert.deepEqual(pick(filter({ status: ['nostats'] })), ['delta']);
  assert.deepEqual(pick(filter({ type: ['UNIT3D'] })), ['alpha', 'beta']);
});

test('choices in a group widen, groups narrow', () => {
  assert.deepEqual(pick(filter({ status: ['live', 'unreachable'] })), ['alpha', 'beta', 'eps']);
  assert.deepEqual(pick(filter({ status: ['live'], type: ['UNIT3D'] })), ['alpha']);
  assert.deepEqual(pick(filter({ alerts: ['event'] })), ['eps']);
  assert.deepEqual(pick(filter({ alerts: ['event'], type: ['UNIT3D'] })), []);
});

test('alerts: an event, unread mail, and a login due or an expired cookie', () => {
  assert.deepEqual(pick(filter({ alerts: ['mail'] })), ['eps']);
  assert.deepEqual(pick(filter({ alerts: ['login'] })), []);
  assert.deepEqual(pick(filter({ alerts: ['login'] }), { beta: { cookie_expired: true } as never }), ['beta']);
  assert.deepEqual(pick(filter({ alerts: ['event', 'login'] }), { beta: { cookie_expired: true } as never }), ['beta', 'eps']);
  const due = { ...cache, alpha: stats({ ratio: 2, login_days_remaining: 5 }) };
  assert.deepEqual(ids(f.filterTrackers(trackers, due, filter({ alerts: ['login'] }))), ['alpha']);
});

test('the saved filter is read back, and anything unreadable in it dropped', () => {
  f.saveFilter(filter({ status: ['live'], type: ['UNIT3D'], alerts: ['event'] }));
  assert.deepEqual(f.loadFilter(), filter({ status: ['live'], type: ['UNIT3D'], alerts: ['event'] }));
  localStorage.setItem('yata.dashboard.filter', JSON.stringify({ status: ['live', 'bogus', 7], action: 'mail', event: 'yes' }));
  assert.deepEqual(f.loadFilter(), filter({ status: ['live'] }));
  // Saved when Disabled was a status, and an event and "needs action" apart.
  localStorage.setItem('yata.dashboard.filter', JSON.stringify({ status: ['live', 'disabled'], event: true, action: ['mail', 'bogus'] }));
  assert.deepEqual(f.loadFilter(), filter({ status: ['live'], disabled: true, alerts: ['event', 'mail'] }));
  localStorage.setItem('yata.dashboard.filter', '{not json');
  assert.deepEqual(f.loadFilter(), f.emptyFilter());
  localStorage.removeItem('yata.dashboard.filter');
});

// ── On the page ─────────────────────────────────────────────────────────────

const settings = state.appSettings;
const draw = () => {
  keepFocus(() => grid.renderGrid(trackers, cache, () => {}, settings, {}));
  keepFocus(() => renderTable(trackers, cache, settings, new Set(), '', 'asc',
    state.COL_DEFS.map(c => ({ key: c.key, visible: true })) as never, { onSort() {} } as never));
};
bar.setFilterRerender(draw);
const cards = () => [...doc.querySelectorAll<HTMLElement>('#tracker-grid .tracker-card')].map(c => c.id.replace('card-', ''));
const rows = () => [...doc.querySelectorAll<HTMLElement>('#tracker-tbody tr.tr-main')].map(r => r.id.replace('trow-', ''));
const chip = (where: string, group: string, value: string) => {
  const el = doc.querySelector<HTMLElement>(`#${where} .df-chip[data-filter="${group}"][data-value="${value}"]`);
  assert.ok(el, `no ${group}:${value} chip in #${where}`);
  return el;
};
const summary = (where: string) => doc.querySelector(`#${where} .df-summary`)?.textContent?.replace(/\s+/g, ' ').trim() ?? '';

test('the grid and the table share one filter, and a chip in either sets it', () => {
  draw();
  assert.deepEqual(cards(), ['alpha', 'beta', 'delta', 'eps']);
  assert.equal(summary('grid-filters'), '');
  assert.equal(chip('grid-filters', 'status', 'live').textContent, 'Live2');
  // Every button sits in a titled group; Disabled with the statuses.
  assert.deepEqual([...doc.querySelectorAll('#grid-filters .df-group')].map(g => g.querySelector('.df-label')?.textContent), ['Status', 'Type', 'Alerts']);
  assert.equal(doc.querySelectorAll('#grid-filters > .df-chip, #grid-filters > .df-group > .df-chip').length, 0);
  assert.ok(doc.querySelector('#grid-filters .df-group[aria-label="Status"] .df-chip[data-value="disabled"]'), 'Disabled is a Status choice');
  assert.equal(chip('grid-filters', 'alerts', 'event').textContent, 'Event1');

  chip('grid-filters', 'status', 'live').click();
  assert.deepEqual(cards(), ['alpha', 'eps']);
  assert.deepEqual(rows(), ['alpha', 'eps']);
  assert.match(summary('table-filters'), /^Showing 2 of 4 Clear$/);
  assert.equal(chip('table-filters', 'status', 'live').getAttribute('aria-pressed'), 'true');
  assert.deepEqual(JSON.parse(localStorage.getItem('yata.dashboard.filter')!).status, ['live']);

  chip('table-filters', 'type', 'UNIT3D').click();
  assert.deepEqual(cards(), ['alpha']);
  assert.deepEqual(rows(), ['alpha']);

  doc.querySelector<HTMLElement>('#grid-filters .df-clear')!.click();
  assert.deepEqual(cards(), ['alpha', 'beta', 'delta', 'eps']);
  assert.equal(summary('grid-filters'), '');
});

test('Disabled shows a disabled tracker dimmed, with what Yata last had and nothing to retry', () => {
  state.setScrapeStatus({ gamma: { allowed: false, reason: 'api_only' } as never });
  draw();
  chip('grid-filters', 'status', 'disabled').click();
  assert.deepEqual(cards(), ['gamma', 'zeta']);
  assert.deepEqual(rows(), ['gamma', 'zeta']);
  // The status chips count the disabled trackers now; none can be unreachable.
  assert.equal(chip('grid-filters', 'status', 'live').textContent, 'Has stats1');
  assert.equal(chip('grid-filters', 'status', 'nostats').textContent, 'No stats1');
  assert.ok(!doc.querySelector('#grid-filters .df-chip[data-value="unreachable"]'), 'no unreachable chip');
  assert.match(summary('grid-filters'), /^Showing 2 of 2 Clear$/);
  chip('grid-filters', 'status', 'nostats').click();
  assert.deepEqual(cards(), ['zeta']);
  assert.match(doc.getElementById('card-zeta')?.textContent ?? '', /nothing recorded/);
  chip('grid-filters', 'status', 'nostats').click();
  const card = doc.getElementById('card-gamma')!;
  assert.ok(card.classList.contains('tracker-card--disabled'));
  assert.ok(!card.classList.contains('error-state'), 'a disabled tracker is not offline');
  assert.match(card.querySelector('.card-disabled-msg')?.textContent ?? '', /Disabled/);
  assert.match(card.querySelector('.card-username')?.textContent ?? '', /alice/);
  assert.equal(card.querySelector('[data-focus-key^="card-retry"]'), null);
  assert.equal(card.querySelector('.scrape-limit-badge'), null, 'nothing is scraped, so no scrape badge');
  assert.ok(doc.getElementById('trow-gamma')!.classList.contains('row-disabled'));
  // Opened in the table, it says so too, with nothing to retry.
  keepFocus(() => renderTable(trackers, cache, settings, new Set(['gamma']), '', 'asc',
    state.COL_DEFS.map(c => ({ key: c.key, visible: true })) as never, { onSort() {} } as never));
  const open = doc.getElementById('trow-exp-gamma')!;
  assert.match(open.textContent ?? '', /Disabled: what Yata last had/);
  assert.equal(open.querySelector('[data-focus-key^="retry:"]'), null);
  doc.querySelector<HTMLElement>('#grid-filters .df-clear')!.click();
  state.setScrapeStatus({});
});

test('a tracker that has shut down counts as disabled', () => {
  const gone = tracker('gone', { retired: true });
  const all = [tracker('alpha'), gone];
  const had = { alpha: stats({ uploaded: '2.00 TiB', downloaded: '1.00 TiB' }), gone: stats({ uploaded: '8.00 TiB', downloaded: '1.00 TiB' }) };
  const at = (tracker_id: string, day: number, field: string, value: number) =>
    ({ tracker_id, recorded_at: 1_800_000_000 + day * 86_400, field, value }) as HistoryPoint;
  const day = (id: string, up: number) => [at(id, 0, 'uploaded', up), at(id, 0, 'downloaded', 1024), at(id, 7, 'uploaded', up + 10), at(id, 7, 'downloaded', 1024)];

  // Its numbers and its history are in no total.
  aggCards.renderAggCards(all, had, [...day('alpha', 2048), ...day('gone', 8192)]);
  assert.equal(doc.getElementById('g-agg-up')!.textContent, '2.00 TiB');
  assert.match(doc.getElementById('g-delta-up')!.textContent ?? '', /\+10\.00 GiB/);

  const drawAll = () => keepFocus(() => grid.renderGrid(all, had, () => {}, settings, {}));
  bar.setFilterRerender(drawAll);
  drawAll();
  assert.deepEqual(cards(), ['alpha']);
  chip('grid-filters', 'status', 'disabled').click();
  assert.deepEqual(cards(), ['gone']);
  const card = doc.getElementById('card-gone')!;
  assert.ok(card.classList.contains('tracker-card--disabled'));
  assert.match(card.querySelector('.card-disabled-msg')?.textContent ?? '', /^This tracker has shut down: what Yata last had\.$/);
  bar.setFilterRerender(draw);
  doc.querySelector<HTMLElement>('#grid-filters .df-clear')!.click();
});

test('the grid knows when new stats move a tracker out of its filter', () => {
  draw();
  chip('grid-filters', 'status', 'live').click();
  assert.equal(grid.gridFilterStale(trackers, cache), false);
  const down = { ...cache, alpha: stats({ ratio: 2 }, { ok: false, error_kind: 'timeout' }) };
  assert.equal(grid.gridFilterStale(trackers, down), true);
  doc.querySelector<HTMLElement>('#grid-filters .df-clear')!.click();
});

test('with every tracker of one type the Type group is left out', () => {
  const same = [tracker('alpha'), tracker('beta')];
  keepFocus(() => grid.renderGrid(same, cache, () => {}, settings, {}));
  assert.equal(doc.querySelector('#grid-filters .df-chip[data-filter="type"]'), null);
  assert.ok(doc.querySelector('#grid-filters .df-chip[data-filter="status"]'));
});

test('a chosen type whose trackers are gone stays listed, so it can be turned off', () => {
  draw();
  chip('grid-filters', 'type', 'Manual entry').click();
  const left = [tracker('alpha'), tracker('beta')];
  bar.setFilterRerender(() => keepFocus(() => grid.renderGrid(left, cache, () => {}, settings, {})));
  keepFocus(() => grid.renderGrid(left, cache, () => {}, settings, {}));
  const gone = chip('grid-filters', 'type', 'Manual entry');
  assert.equal(gone.getAttribute('aria-pressed'), 'true');
  gone.click();
  assert.deepEqual(cards(), ['alpha', 'beta']);
  bar.setFilterRerender(draw);
});

test('a chip that would match nothing is left out, unless it is chosen', () => {
  draw();
  assert.ok(chip('grid-filters', 'status', 'unreachable'));
  for (const value of ['login', 'notifications']) {
    assert.ok(!doc.querySelector(`#grid-filters .df-chip[data-filter="alerts"][data-value="${value}"]`), value);
  }
  chip('grid-filters', 'alerts', 'mail').click();
  // The mail is read: the chosen chip stays, at 0, so it can be turned off.
  const read = { ...cache, eps: stats({ ratio: 1 }) };
  keepFocus(() => grid.renderGrid(trackers, read, () => {}, settings, {}));
  assert.equal(chip('grid-filters', 'alerts', 'mail').textContent, 'Mail0');
  doc.querySelector<HTMLElement>('#grid-filters .df-clear')!.click();
  // With nothing to choose in it, a group goes too.
  keepFocus(() => grid.renderGrid(trackers, read, () => {}, settings, {}));
  assert.doesNotMatch(doc.getElementById('grid-filters')!.textContent ?? '', /Alerts/);
});

test('hidden in Settings, the bar filters nothing; shown again, the filter is back', () => {
  draw();
  chip('grid-filters', 'status', 'live').click();
  state.setAppSettings({ ...state.appSettings, show_filter_bar: false });
  draw();
  assert.equal(doc.getElementById('grid-filters')!.innerHTML, '');
  assert.equal(doc.getElementById('table-filters')!.innerHTML, '');
  assert.deepEqual(cards(), ['alpha', 'beta', 'delta', 'eps']);
  assert.deepEqual(rows(), ['alpha', 'beta', 'delta', 'eps']);
  // All disabled: there is no Disabled chip to point to.
  const off = [tracker('gamma', { enabled: false })];
  keepFocus(() => grid.renderGrid(off, cache, () => {}, settings, {}));
  assert.match(doc.getElementById('tracker-grid')!.textContent ?? '', /Settings → Trackers\.$/);
  state.setAppSettings({ ...state.appSettings, show_filter_bar: true });
  draw();
  assert.deepEqual(cards(), ['alpha', 'eps']);
  doc.querySelector<HTMLElement>('#grid-filters .df-clear')!.click();
});
