// Run with `npm test` in web/.
// What the charts on the History view and the Detail page draw, from the
// history server's answer.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { HistorySeriesResponse, RankStint, Tracker } from '../src/types';
import { openPage, until } from './page.ts';

const DAY = 86400;
const now = Math.floor(Date.now() / 1000);
const ago = (days: number) => now - days * DAY;

/** What the history server answers. */
let reply: HistorySeriesResponse;
const answer = (extra: Partial<HistorySeriesResponse> = {}, days = 30) => {
  const series = ['uploaded', 'uptime'].map(field => ({
    tracker_id: 'alpha', field, unit: field === 'uptime' ? 'percent' : 'GiB',
    points: Array.from({ length: days + 1 }, (_, i): [number, number] => [ago(days - i), field === 'uptime' ? 100 : 500 + i]),
  }));
  reply = { range: { from: ago(days), to: now, granularity: 'daily' }, series, events: [], outages: [], ...extra } as HistorySeriesResponse;
};
answer();

const page = openPage(r => r.path.startsWith('/api/history') ? { body: reply } : undefined);
const state = await import('../src/state.ts');
const detail = await import('../src/views/detail.ts');
const history = await import('../src/views/history.ts');

const doc = page.document;
const $$ = (sel: string) => [...doc.querySelectorAll<HTMLElement>(sel)];
const $ = (sel: string): HTMLElement => {
  const el = doc.querySelector<HTMLElement>(sel);
  assert.ok(el, `${sel} is not on the page`);
  return el;
};

const alpha = { id: 'alpha', name: 'Alpha', abbr: '', def_key: 'madeup', url: '', type: 'unit3d', enabled: true, targets: {}, target_group: '' } as unknown as Tracker;
state.setTrackers([alpha]);

/** The Detail page open with these charts, once they are drawn. */
async function openDetail(charts: string[]): Promise<void> {
  localStorage.setItem('yata.detail.metrics', JSON.stringify({ alpha: charts }));
  detail.openTrackerDetail('alpha');
  await until(() => $$('.detail-chart').every(e => e.childElementCount > 0 && !/Loading/.test(e.textContent!)), 'the charts');
}

// ── Time in each rank ───────────────────────────────────────────────────────

const stint = (rank: string, from: number, to: number, extra: Partial<RankStint> = {}): RankStint =>
  ({ tracker_id: 'alpha', rank, from: ago(from), to: ago(to), at_least: false, ...extra });
const rankRows = () => $$('.rank-time-row').map(r =>
  [...r.querySelectorAll('.rank-time-name, .rank-time-len')].map(e => e.textContent!.trim()).join(': '));

test('the time in each rank is added up, the rank held now marked', async () => {
  state.setGroupDefs({ madeup: [{ name: 'Elite', requirements: {}, style: { color: '#e69600' } }] } as never);
  answer({ ranks: [
    stint('User', 105, 100, { at_least: true }),
    stint('<b>Elite</b>', 100, 80),
    stint('User', 80, 70),
    stint('Elite', 70, 10),
    stint('Elite', 10, 0, { tracker_id: 'beta' }),
    stint('Legend', 10, 9.5),
    stint('Elite', 9.5, 0),
  ] });
  await openDetail(['rank_time', 'uploaded']);
  assert.ok(page.sent.some(r => r.path.startsWith('/api/history') && /\brank\b/.test(decodeURIComponent(r.path))), 'ranks are asked for');
  assert.deepEqual(rankRows(), ['User: 15D+', '<b>Elite</b>: 20D', 'Elite: 2M 1W so far', 'Legend: under a day']);
  assert.equal($$('.rank-time-row.is-held').length, 1);
  assert.equal($$('.rank-time-bar > span')[2].getAttribute('style'), 'width:100.0%;background:#e69600');
  assert.match($('.rank-time-row').title, /^User: \d{4}-\d\d-\d\d to \d{4}-\d\d-\d\d, where your history begins; /);
  assert.equal($$('.detail-chart-open').length, 1, 'History has no such chart to open');
});

test('a tracker with no rank recorded says so', async () => {
  answer({ ranks: [] });
  await openDetail(['rank_time']);
  assert.match($('#dchart-rank_time').textContent!, /No rank recorded yet/);
});

test('the Charts menu adds and removes a chart', async () => {
  answer();
  await openDetail(['uploaded']);
  const set = (key: string, on: boolean) => {
    const box = $(`#detail-metrics-menu [data-metric="${key}"]`) as HTMLInputElement;
    box.checked = on;
    box.dispatchEvent(new Event('change'));
  };
  const shown = () => $$('.detail-chart').map(e => e.id);
  set('rank_time', true);
  assert.deepEqual(shown(), ['dchart-uploaded', 'dchart-rank_time']);
  set('rank_time', false);
  set('uploaded', false);
  assert.deepEqual(shown(), ['dchart-uploaded'], 'the last one stays');
});

// ── Outages ─────────────────────────────────────────────────────────────────

const outage = (from: number, to: number, tracker_id = 'alpha') => ({ tracker_id, from, to, kind: 'connection_api', reason: 'timeout' });
const shaded = (sel: string) => $$(`${sel} .hc-band-foot title`).map(e => e.textContent!);

test('a chart shades the times its tracker was unreachable', async () => {
  answer({ outages: [
    outage(ago(40), ago(28)),
    outage(ago(20), ago(18)),
    outage(ago(10), ago(10) + 60), // too short to see at this width
    outage(ago(3), now),
    outage(ago(15), ago(12), 'beta'),
  ] });
  await openDetail(['uploaded', 'uptime']);
  const titles = shaded('#dchart-uploaded');
  assert.equal(titles.length, 3);
  assert.match(titles[0], /^API unreachable: .+ · \d{4}-\d\d-\d\d \d\d:\d\d to \d{4}-\d\d-\d\d \d\d:\d\d$/);
  assert.match(titles[2], / · since \d{4}-\d\d-\d\d \d\d:\d\d$/, 'it is still down');
  const left = Number($('#dchart-uploaded .hc-band').getAttribute('x'));
  assert.equal(left, 52, 'one under way before the chart begins starts at its edge');
  assert.deepEqual(shaded('#dchart-uptime'), [], 'its line shows it already');
});

test('History shades them with the connection changes overlay, for one tracker', async () => {
  answer({ outages: [outage(ago(20), ago(18))] });
  history.presetHistory('uploaded', ['alpha']);
  $('#view-history').style.display = '';
  history.renderHistory([alpha, { ...alpha, id: 'beta' }]);
  await until(() => !!doc.querySelector('#hist-chart svg'), 'the chart');
  const overlay = $('#hist-overlays-menu [data-ov="connections"]') as HTMLInputElement;
  const set = (on: boolean) => { overlay.checked = on; overlay.dispatchEvent(new Event('change')); };
  set(false);
  assert.equal(shaded('#hist-chart').length, 0);
  set(true);
  assert.equal(shaded('#hist-chart').length, 1);
  $('#hist-sel-all').click();
  await until(() => $$('#hist-trackers .active').length === 2, 'both trackers');
  await new Promise(r => setTimeout(r, 30));
  assert.equal(shaded('#hist-chart').length, 0);
});
