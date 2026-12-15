// Run with `npm test` in web/.
// A rank held beside the main one (a def's second_rank, such as a chosen
// class): its badge, the order the def gives, and that its stat isn't listed
// again as a row.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { AppSettings, SecondRank, Tracker, TrackerStatsResponse } from '../src/types';
import { openPage, until } from './page.ts';

const page = openPage(r => r.path.startsWith('/api/history')
  ? { body: { range: { from: 0, to: 1, granularity: 'daily' }, series: [], events: [], outages: [] } } : undefined);
const state = await import('../src/state.ts');
const detail = await import('../src/views/detail.ts');
const grid = await import('../src/views/grid.ts');
const { renderTable } = await import('../src/views/table.ts');
const { buildStatsPanel } = await import('../src/components/profile.ts');
const { readableValue, renderSecondRank } = await import('../src/utils/group.ts');

const doc = page.document;
const $$ = (sel: string) => [...doc.querySelectorAll<HTMLElement>(sel)];
const text = (e: Element) => e.textContent!.replace(/\s+/g, ' ').trim();

const classRank: SecondRank = {
  field: 'class', label: 'Class',
  values: [{ match: 'night_owl', name: 'Night Owl', style: { color: '#3b82f6', icon: 'fas fa-moon' } }],
};
const tracker = (second_rank?: SecondRank) =>
  ({ id: 'alpha', name: 'Alpha', abbr: '', def_key: 'madeup', url: '', type: 'unit3d', enabled: true,
    targets: {}, target_group: '', ...(second_rank ? { second_rank } : {}) }) as Tracker;
const stats = (fields: Record<string, unknown>) =>
  ({ ok: true, fields: Object.fromEntries(Object.entries(fields).map(([k, value]) => [k, { value, source: 'api' }])) }) as unknown as TrackerStatsResponse;
const plain: AppSettings = { ...state.appSettings, group_name_style: 'plain' };
const styled: AppSettings = { ...state.appSettings, group_name_style: 'styled' };

test('a lowercase slug is made readable; a tracker\'s own spelling is kept', () => {
  assert.equal(readableValue('swarm_keeper'), 'Swarm Keeper');
  assert.equal(readableValue('team-niche'), 'Team Niche');
  assert.equal(readableValue('tanker'), 'Tanker');
  assert.equal(readableValue('Power User'), 'Power User');
  assert.equal(readableValue('VIP'), 'VIP');
  assert.equal(readableValue('elite_Uploader'), 'elite_Uploader');
});

test('the badge names a listed value, styles it, and says what it is', () => {
  const badge = renderSecondRank(tracker(classRank), stats({ class: 'NIGHT_OWL' }), styled);
  assert.match(badge, />.*Night Owl<\/span>$/);
  assert.match(badge, /title="Class: Night Owl"/);
  assert.match(badge, /color:#3b82f6/);
  assert.match(badge, /fas fa-moon/);
  // Plain badges carry no style, like the rank's.
  const p = renderSecondRank(tracker(classRank), stats({ class: 'night_owl' }), plain);
  assert.doesNotMatch(p, /color:|fa-moon/);
  assert.match(p, /Night Owl/);
});

test('an unlisted value shows as reported, a slug made readable', () => {
  assert.match(renderSecondRank(tracker(classRank), stats({ class: 'early_bird' }), styled), />Early Bird<\/span>$/);
  assert.match(renderSecondRank(tracker({ field: 'side' }), stats({ side: 'Gold Uploader' }), styled), />Gold Uploader<\/span>$/);
  // No label: no hover text.
  assert.doesNotMatch(renderSecondRank(tracker({ field: 'side' }), stats({ side: 'x' }), styled), /title=/);
});

test('nothing shows without a second rank or its stat', () => {
  assert.equal(renderSecondRank(tracker(), stats({ class: 'night_owl' }), styled), '');
  assert.equal(renderSecondRank(tracker(classRank), stats({}), styled), '');
  assert.equal(renderSecondRank(tracker(classRank), stats({ class: '  ' }), styled), '');
  assert.equal(renderSecondRank(tracker(classRank), undefined, styled), '');
});

test('the second rank\'s own style dresses a value its values don\'t style', () => {
  const ladder: SecondRank = {
    field: 'upload_group', label: 'Upload group', style: { color: '#00c957', icon: 'fa-solid fa-upload' },
    values: [{ match: 'Master Uploader', style: { color: '#d3af37' } }],
  };
  const unlisted = renderSecondRank(tracker(ladder), stats({ upload_group: 'Trainee Uploader' }), styled);
  assert.match(unlisted, />.*Trainee Uploader<\/span>$/);
  assert.match(unlisted, /color:#00c957/);
  assert.match(unlisted, /fa-solid fa-upload/);
  const listed = renderSecondRank(tracker(ladder), stats({ upload_group: 'Master Uploader' }), styled);
  assert.match(listed, /color:#d3af37/);
  assert.doesNotMatch(listed, /#00c957/);
});

test('a def value\'s style is checked like a rank\'s', () => {
  const hostile: SecondRank = { field: 'class', values: [{ match: 'x', style: { color: 'red;background:url(//evil.example)', icon: 'fa"><script>' } }] };
  const badge = renderSecondRank(tracker(hostile), stats({ class: 'x' }), styled);
  assert.doesNotMatch(badge, /evil|<script>/);
});

const badgeNames = (sel: string) => $$(`${sel} .badge-group`).map(text);

test('card and table: beside the rank, before it when the def says so', () => {
  const s = { alpha: stats({ group: 'Member', class: 'night_owl', uploaded: '1 TiB' }) };
  const cols = state.COL_DEFS.map(c => ({ key: c.key, visible: true })) as never;

  grid.renderGrid([tracker(classRank)], s, () => {}, plain, {});
  assert.deepEqual(badgeNames('.card-user'), ['Member', 'Night Owl']);
  renderTable([tracker(classRank)], s, plain, new Set(), '', 'asc', cols, { onSort() {} } as never);
  assert.deepEqual(badgeNames('.td-rank-badges'), ['Member', 'Night Owl']);

  const first = { ...classRank, before_rank: true };
  grid.renderGrid([tracker(first)], s, () => {}, plain, {});
  assert.deepEqual(badgeNames('.card-user'), ['Night Owl', 'Member']);
  renderTable([tracker(first)], s, plain, new Set(), '', 'asc', cols, { onSort() {} } as never);
  assert.deepEqual(badgeNames('.td-rank-badges'), ['Night Owl', 'Member']);
  // The rank's perks show on hovering its own wrapper, which holds only it.
  assert.deepEqual(badgeNames('.td-group-wrap'), ['Member']);

  // A tracker with no rank at all still shows its class.
  const noRank = { alpha: stats({ class: 'night_owl' }) };
  grid.renderGrid([tracker(classRank)], noRank, () => {}, plain, {});
  assert.deepEqual(badgeNames('.card-user'), ['Night Owl']);
  renderTable([tracker(classRank)], noRank, plain, new Set(), '', 'asc', cols, { onSort() {} } as never);
  assert.deepEqual(badgeNames('.td-rank-badges'), ['Night Owl']);
  assert.equal($$('.td-group-wrap').length, 0);
});

test('its stat is not listed again as a row; without a second rank it is', () => {
  const s = stats({ class: 'night_owl', uploaded: '1 TiB' });
  assert.doesNotMatch(buildStatsPanel(tracker(classRank), s, plain), /night_owl/);
  assert.match(buildStatsPanel(tracker(), s, plain), /night_owl/);
  // The card's More Stats boxes.
  const card = () => text(doc.getElementById('tracker-grid')!);
  grid.renderGrid([tracker(classRank)], { alpha: s }, () => {}, plain, {});
  assert.doesNotMatch(card(), /night_owl/);
  grid.renderGrid([tracker()], { alpha: s }, () => {}, plain, {});
  assert.match(card(), /night_owl/);
});

test('Detail shows it beside the rank, and not in its stats', async () => {
  state.setTrackers([tracker({ ...classRank, before_rank: true })]);
  state.setGroupDefs({});
  for (const id of Object.keys(state.statsCache)) delete state.statsCache[id];
  state.statsCache['alpha'] = stats({ group: 'Member', class: 'night_owl', uploaded: '1 TiB' });
  detail.openTrackerDetail('alpha');
  await until(() => $$('.detail-title').length > 0 && $$('#detail-stats .exp-stat').length > 0, 'the page');
  assert.deepEqual(badgeNames('.detail-title'), ['Night Owl', 'Member']);
  assert.doesNotMatch(text($$('#detail-stats')[0]), /night_owl|Night Owl/);
});
