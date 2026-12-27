// Run with `npm test` in web/.
// The dashboard's own page: where keyboard focus goes as dialogs open and
// views are redrawn, a card's targets, and the History view's selection.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { AppSettings, Tracker, TrackerGroupMap, TrackerStatsResponse } from '../src/types';
import { openPage, until } from './page.ts';

/** The history server's answers wait here until a test lets them go. */
let held: (() => void)[] = [];
const page = openPage(async r => {
  if (!r.path.startsWith('/api/history')) return undefined;
  await new Promise<void>(go => held.push(go));
  return { body: { series: [], events: [], range: { from: 1, to: 2 } } };
});

const state = await import('../src/state.ts');
const { keepFocus } = await import('../src/utils/controls.ts');
const { fmtSeedTimeStacked } = await import('../src/utils/format.ts');
const { parseSeedTime } = await import('../src/utils/parse.ts');
const { modalFocusFor, PopoverFocus } = await import('../src/utils/dialog.ts');
const { openColCustomizer } = await import('../src/components/cols.ts');
const { renderTable } = await import('../src/views/table.ts');
const grid = await import('../src/views/grid.ts');
const history = await import('../src/views/history.ts');

const doc = page.document;
const $ = <T extends HTMLElement = HTMLElement>(sel: string): T => {
  const el = doc.querySelector<T>(sel);
  assert.ok(el, `${sel} is not on the page`);
  return el;
};
const keyed = (key: string) => $(`[data-focus-key="${key}"]`);
const focused = () => (doc.activeElement as HTMLElement | null)?.dataset?.focusKey;

const tracker = (id: string, extra: Partial<Tracker> = {}) =>
  ({ id, name: id, abbr: '', def_key: 'madeup', url: '', type: 'unit3d', enabled: true, targets: {}, target_group: '', ...extra }) as Tracker;
const stats = (fields: Record<string, unknown>) =>
  ({ ok: true, fields: Object.fromEntries(Object.entries(fields).map(([k, value]) => [k, { value, source: 'api' }])) }) as unknown as TrackerStatsResponse;
const settings: AppSettings = state.appSettings;

const drawTable = () => keepFocus(() => renderTable([tracker('alpha'), tracker('beta')], {}, settings, new Set(),
  '', 'asc', state.COL_DEFS.map(c => ({ key: c.key, visible: true })) as never, { onSort() {} } as never));
const drawGrid = (trackers: Tracker[], cache: Record<string, TrackerStatsResponse> = {}, groups: TrackerGroupMap = {}) =>
  keepFocus(() => grid.renderGrid(trackers, cache, () => {}, settings, groups));

// ── Keyboard focus ──────────────────────────────────────────────────────────

test('a redraw puts focus back on the control it replaced', () => {
  drawTable();
  keyed('sort:ratio').focus();
  const before = doc.activeElement;
  drawTable();
  assert.equal(focused(), 'sort:ratio');
  assert.notEqual(doc.activeElement, before, 'the table was not redrawn');

  drawGrid([tracker('alpha'), tracker('beta')]);
  keyed('card-name:beta').focus();
  drawGrid([tracker('alpha'), tracker('beta')]);
  assert.equal(focused(), 'card-name:beta');
  drawGrid([tracker('alpha')]);
  assert.equal(focused(), undefined, 'its card is gone, and nothing stands in for it');
});

test('a dialog holds focus while it is open, and gives it back to a replaced opener', () => {
  drawTable();
  keyed('cols').focus();
  const opener = doc.activeElement;
  openColCustomizer(state.COL_DEFS.map(c => ({ key: c.key, visible: true })) as never);

  const dialog = $('#col-modal');
  assert.ok(dialog.contains(doc.activeElement), 'focus moved into the dialog');
  const behind = [...doc.body.children].filter(e => e !== dialog && e.id !== 'toast-container') as HTMLElement[];
  assert.ok(behind.length && behind.every(e => e.inert), 'the page behind is out of reach');

  // Tab and Shift+Tab wrap at its ends.
  const press = (shiftKey: boolean) => {
    const e = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true });
    doc.activeElement!.dispatchEvent(e);
    return e.defaultPrevented;
  };
  const first = doc.activeElement;
  assert.equal(press(true), true);
  const last = doc.activeElement as HTMLElement;
  assert.equal(last.textContent, 'Done');
  assert.equal(press(false), true);
  assert.equal(doc.activeElement, first);

  drawTable(); // a refresh, with the dialog open
  assert.equal(opener!.isConnected, false);
  modalFocusFor(dialog)!.close();
  assert.ok(behind.every(e => !e.inert), 'the page is back in reach');
  assert.equal(focused(), 'cols');
});

test('a popover gives focus back to a replaced opener, unless the user moved on', () => {
  drawTable();
  doc.body.insertAdjacentHTML('beforeend', '<div id="pop"><button id="in-pop">x</button></div>');
  const popover = new PopoverFocus(() => $('#pop'));

  keyed('expand:alpha').focus();
  popover.open(doc.activeElement as HTMLElement);
  assert.equal(doc.activeElement!.id, 'in-pop');
  drawTable();
  popover.close();
  assert.equal(focused(), 'expand:alpha');

  popover.open(keyed('expand:alpha'));
  keyed('expand:beta').focus();
  popover.close();
  assert.equal(focused(), 'expand:beta');
  $('#pop').remove();
});

// ── Targets ─────────────────────────────────────────────────────────────────

test("a card shows the target rank's requirements, met, unmet and not reported", () => {
  const groups = { madeup: [{
    name: 'Elite',
    requirements: { min_counts: [{ field: 'seeding', count: 20, label: 'Torrents' }], any_of: [{ min_ratio: 2 }, { min_uploads: 5 }] },
  }] } as unknown as TrackerGroupMap;
  const alpha = tracker('alpha', { target_group: 'Elite', targets: { uploaded: '2 TiB', seed_size: '1 TiB' } });
  drawGrid([alpha], { alpha: stats({ uploaded: '1.00 TiB', ratio: 4, seeding: 30 }) }, groups);

  const rows = [...$('#card-alpha').querySelectorAll<HTMLElement>('.target-row')].map(r => ({
    label: r.querySelector('.target-lbl')!.textContent,
    width: r.querySelector<HTMLElement>('.progress-fill')?.style.width ?? 'not available',
    either: !!r.closest('.anyof-alt'),
  }));
  assert.deepEqual(rows, [
    { label: 'Uploaded', width: '50.0%', either: false },
    { label: 'Seed Size', width: 'not available', either: false },
    { label: 'Torrents', width: '100.0%', either: false },
    { label: 'Ratio', width: '100.0%', either: true },
    { label: 'Total Uploads', width: 'not available', either: true },
  ]);
});

// The rank aimed for needn't be the next one, so the time isn't called that.
test('the time beside Targets is the estimate alone, with a plus for "at least"', () => {
  const beside = (extra: Record<string, string>, days = 400) => {
    const alpha = tracker('alpha', { target_group: 'Elite', targets: { total_seedtime: String(500 * 86400), ...extra } });
    drawGrid([alpha], { alpha: stats({ total_seedtime: days * 86400, seeding: 10, ratio: 1 }) }, { madeup: [{ name: 'Elite' }] } as unknown as TrackerGroupMap);
    return $('#card-alpha .targets-eta').textContent;
  };
  assert.equal(beside({}), '≈ 10D');
  assert.equal(beside({ ratio: '2' }), '≈ 10D+', "a ratio can't be projected");
  assert.equal(beside({}, 500), 'Eligible now');
});

test('a total seed time target counts every torrent seeding toward it', () => {
  const row = (fields: Record<string, unknown>) => {
    drawGrid([tracker('alpha', { targets: { total_seedtime: String(500 * 86400) } })], { alpha: stats({ ratio: 1, ...fields }) });
    return $('#card-alpha .target-row');
  };
  let r = row({ total_seedtime: 400 * 86400, seeding: 10 });
  assert.match(r.textContent!, /Total Seed Time\s+1Y 1M 5D \/ 1Y 4M 2W 1D\s+≈ 10D/);
  assert.equal(r.querySelector<HTMLElement>('.progress-fill')!.style.width, '80.0%');
  r = row({ total_seedtime: 400 * 86400, seeding: 0 });
  assert.equal(r.querySelector('.target-eta'), null, 'nothing is seeding, so it never gets there');
  r = row({ total_seedtime: '1Y 6M', seeding: 10 });
  assert.equal(r.querySelector<HTMLElement>('.progress-fill')!.style.width, '100.0%');
  assert.match(row({}).textContent!, /Not available/);
});

test("a seed time of the tracker's own is laid out like any other", () => {
  drawGrid([tracker('alpha')], { alpha: stats({ active_avg_seed_time: '6M 2W 15h 25m 44s', best_seed_time: '6 days', site_rank: '15h 25m' }) });
  const value = (label: string) => [...doc.querySelectorAll('#card-alpha .stat-item')]
    .find(i => i.querySelector('.stat-label')!.textContent === label)!.querySelector('.stat-value')!;
  assert.equal(value('Active Avg Seed Time').innerHTML, fmtSeedTimeStacked(parseSeedTime('6M 2W 15h 25m 44s')));
  assert.equal(value('Site Rank').innerHTML, '15h 25m');
  assert.equal(value('Best Seed Time').innerHTML, '6 days', "one it can't read is shown as it came");
});

test("a tracker's own text is shown, not run", () => {
  drawGrid([tracker('alpha', { name: '<img src=x>' })], { alpha: stats({ ratio: 1, username: '<b>bob</b>' }) });
  assert.equal($('#card-alpha').querySelector('img[src="x"], b'), null);
  assert.match($('#card-alpha').textContent!, /<img src=x>/);
});

// The cards flow in columns, so a message without this class is split over them.
test('a message in place of the cards spans the whole grid', () => {
  const said = () => $('#tracker-grid > .grid-empty:only-child').textContent!;
  drawGrid([]);
  assert.match(said(), /Welcome to Yata/);
  drawGrid([tracker('off', { enabled: false })]);
  assert.match(said(), /All trackers are disabled/);
  drawGrid([tracker('alpha')]);
  const box = $<HTMLInputElement>('[data-hide="alpha"]');
  box.checked = false;
  box.dispatchEvent(new Event('change', { bubbles: true }));
  drawGrid([tracker('alpha')]);
  assert.match(said(), /Every tracker is hidden/);
  $('#grid-filter-all').click();
});

// ── History ─────────────────────────────────────────────────────────────────

test('History asks for what is selected, and None beats an answer still on its way', async () => {
  const asked = () => page.sent.filter(r => r.path.startsWith('/api/history'))
    .map(r => new URLSearchParams(r.path.split('?')[1]).get('trackers'));
  const release = () => { held.forEach(r => r()); held = []; };
  const lit = () => [...doc.querySelectorAll<HTMLElement>('#hist-trackers .active')].map(e => e.dataset.id);

  $('#view-history').style.display = '';
  history.renderHistory([]);
  assert.match($('#hist-chart').textContent!, /starts the day you add a tracker/);
  history.renderHistory([tracker('alpha'), tracker('beta'), tracker('off', { enabled: false })]);
  assert.deepEqual(asked(), ['alpha,beta']);
  $('#hist-sel-none').click();
  assert.deepEqual(lit(), []);
  assert.match($('#hist-chart').textContent!, /No trackers selected/);
  release();
  await new Promise(r => setTimeout(r, 30)); // the answer arrives
  assert.match($('#hist-chart').textContent!, /No trackers selected/);

  $('#hist-trackers [data-id="beta"]').click();
  assert.deepEqual(asked(), ['alpha,beta', 'beta']);
  assert.deepEqual(lit(), ['beta']);
  $('#hist-sel-all').click();
  assert.deepEqual(asked(), ['alpha,beta', 'beta', 'alpha,beta']);
  assert.deepEqual(lit(), ['alpha', 'beta']);
  release();
  await until(() => !/Loading/.test($('#hist-chart').textContent!), 'the chart');
});
