// Run with `npm test` in web/.
// What the charts on the History view and the Detail page draw, from the
// history server's answer.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { HistorySeriesResponse, Tracker } from '../src/types';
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
