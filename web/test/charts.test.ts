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
const { fmtSignedDelta, rollingRate } = await import('../src/utils/series.ts');
const { groupChangeDirection } = await import('../src/utils/group.ts');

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

test('a change of rank Yata missed makes the time around it a bound', async () => {
  answer({ ranks: [
    stint('User', 120, 100, { at_least: true }),
    stint('Member', 100, 80, { at_most: true }),
    stint('User', 80, 70, { at_most: true }),
    stint('Elite', 70, 10),
  ] });
  await openDetail(['rank_time']);
  assert.deepEqual(rankRows(), ['User: about 1M', 'Member: up to 20D', 'Elite: 2M so far']);
  assert.match($$('.rank-time-row')[1].title, /, with a change of rank Yata didn’t see$/);
});

test('a first day of history is drawn, and a rank held under a day since it began keeps its +', async () => {
  answer({ series: [lineOf('uploaded', 'GiB', () => 500, 0)] as never, ranks: [stint('Leech', 0.5, 0, { at_least: true })] });
  await openDetail(['uploaded', 'rank_time']);
  assert.doesNotMatch($('#dchart-uploaded').textContent!, /No history yet/);
  assert.equal($$('#dchart-uploaded svg').length, 1);
  assert.deepEqual(rankRows(), ['Leech: 12h+ so far']);
});

test('the least time a rank has been held is never rounded up', async () => {
  for (const [sec, want] of [[90 * 60, '1h+'], [119, '1m+'], [60, '1m+'], [30, '30s+'], [0, '0s+']] as const) {
    answer({ ranks: [{ ...stint('Leech', 0, 0, { at_least: true }), from: now - sec }] });
    await openDetail(['rank_time']);
    assert.deepEqual(rankRows(), [`Leech: ${want} so far`]);
    assert.doesNotMatch($('.rank-time-bar > span').getAttribute('style')!, /NaN/);
    detail.closeTrackerDetail();
  }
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

test('the Charts menu opens again after a click elsewhere or Escape closes it', async () => {
  answer();
  await openDetail(['uploaded']);
  const button = $('#detail-metrics-btn');
  const menu = $('#detail-metrics-menu');
  const open = () => !menu.hidden;
  assert.equal(open(), false, 'closed to start with');
  button.click();
  assert.equal(open(), true);
  button.click();
  assert.equal(open(), false);
  button.click();
  doc.body.click();
  assert.equal(open(), false, 'a click elsewhere closes it');
  button.click();
  assert.equal(open(), true, 'it opens after a click elsewhere');
  doc.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
  assert.equal(open(), false, 'Escape closes it');
  button.click();
  assert.equal(open(), true, 'it opens after Escape');
  menu.click();
  assert.equal(open(), true, 'a click inside leaves it open');
});

// ── Per day ─────────────────────────────────────────────────────────────────

test('a rate covers the days up to each point, once there are enough of them', () => {
  const points: [number, number][] = [0, 1, 2, 3, 4, 5, 6, 7, 8].map(d => [d * DAY, d < 5 ? 100 + 10 * d : 140 - 20 * (d - 4)]);
  assert.deepEqual(rollingRate(points, 4).map(([t, v]) => [t / DAY, v]),
    [[2, 10], [3, 10], [4, 10], [5, 2.5], [6, -5], [7, -12.5], [8, -20]]);
  assert.deepEqual(rollingRate([], 7), []);
  assert.deepEqual(rollingRate([[0, 1], [DAY, 2]], 7), [], 'a day is too short to say');
});

const lineOf = (field: string, unit: string, value: (day: number) => number, days: number) => ({
  tracker_id: 'alpha', field, unit,
  points: Array.from({ length: days + 1 }, (_, i): [number, number] => [ago(days - i), value(i)]),
});

test('buffer and ratio per day are charted from zero, and open as a rate in History', async () => {
  answer({ series: [
    lineOf('buffer', 'GiB', d => 900 - 10 * d, 30),
    lineOf('ratio', 'ratio', d => 2 - 0.004 * d, 30),
  ] as never });
  await openDetail(['buffer', 'buffer_rate', 'ratio_rate']);
  assert.equal($$('#dchart-buffer .hc-zero').length, 0);
  assert.equal($$('#dchart-buffer_rate .hc-zero').length, 1);
  const labels = (m: string) => $$(`#dchart-${m} .hc-ylabel`).map(e => e.textContent);
  assert.deepEqual(labels('buffer_rate').at(-1), '0', 'a line wholly below zero still shows it');
  assert.ok(labels('ratio_rate').includes('-0.004'), `ratio labels: ${labels('ratio_rate')}`);

  const buttons = $$('.detail-chart-open').map(b => [b.dataset.metric, b.dataset.mode]);
  assert.deepEqual(buttons, [['buffer', 'value'], ['buffer', 'rate'], ['ratio', 'rate']]);
});

test('a rate chart says what it measures, as History does not', async () => {
  answer({ series: [lineOf('buffer', 'GiB', d => 900 - 10 * d, 30)] as never });
  await openDetail(['buffer', 'buffer_rate']);
  assert.deepEqual($$('.detail-chart-sub').map(e => e.textContent), ['over 7 days']);
  assert.match($('.detail-chart-sub').title, /7 days before it/);
  assert.deepEqual($$('.detail-chart-open').map(b => b.title), ['Open in History', 'Open in History, which goes day by day']);
});

test('a tracker too new for a rate says so', async () => {
  answer({ series: [lineOf('buffer', 'GiB', d => 900 + d, 2)] as never });
  await openDetail(['buffer_rate', 'ratio_rate']);
  assert.match($('#dchart-buffer_rate').textContent!, /Not enough history yet/);
  assert.match($('#dchart-ratio_rate').textContent!, /No history yet/);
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

test('a change of rank reads as a promotion or demotion by the order of the def\'s ranks', () => {
  const ranks = [{ name: 'User' }, { name: 'Power User' }, { name: 'Elite' }] as any;
  assert.equal(groupChangeDirection(ranks, 'User → Power User'), 'promotion');
  assert.equal(groupChangeDirection(ranks, 'elite→power user'), 'demotion');
  assert.equal(groupChangeDirection(ranks, 'User → User'), 'neutral');
  assert.equal(groupChangeDirection(ranks, 'User → Retired'), 'neutral', 'a rank the def does not list');
  assert.equal(groupChangeDirection(undefined, 'User → Elite'), 'neutral', 'no def');
  assert.equal(groupChangeDirection(ranks, 'User'), 'neutral', 'not a change');
  const withStaff = [...ranks, { name: 'Sender', track: 'Staff allocated' }] as any;
  assert.equal(groupChangeDirection(withStaff, 'Elite → Sender'), 'neutral', 'a rank staff give is off the ladder');
  assert.equal(groupChangeDirection(withStaff, 'Sender → User'), 'neutral', 'and so is leaving it');
});

test('a change is always signed, in its own unit', () => {
  assert.equal(fmtSignedDelta('GiB', 2355.2), '+2.30 TiB');
  assert.equal(fmtSignedDelta('GiB', -12.3), '-12.30 GiB');
  assert.equal(fmtSignedDelta('ratio', 0.125), '+0.13');
  assert.equal(fmtSignedDelta('count', -1234), '-1,234');
});
