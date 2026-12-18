// Run with `npm test` in web/.
// The Detail page's progression coach: which ranks are ahead, what it says to
// do about them, and that it keeps out of the way until it's opened.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { GroupDef, Tracker, TrackerStatsResponse } from '../src/types';
import { openPage, until } from './page.ts';

const page = openPage(r => r.path.startsWith('/api/history')
  ? { body: { range: { from: 0, to: 1, granularity: 'daily' }, series: [], events: [], outages: [] } } : undefined);
const state = await import('../src/state.ts');
const detail = await import('../src/views/detail.ts');
const { coachTips, rankOutlook, ranksAhead } = await import('../src/views/coach.ts');
const { renderTargetRow } = await import('../src/views/grid.ts');
const { fmtDueDate } = await import('../src/utils/format.ts');

const rank = (name: string, requirements: GroupDef['requirements'] = {}, track?: string): GroupDef =>
  ({ name, style: {}, requirements, ...(track ? { track } : {}) });
/** A main ladder with an uploaders' one mixed in, then ranks that are given. */
const ladder = [
  rank('Leech'),
  rank('Member', { min_ratio: 0.4 }),
  rank('Keeper', { min_ratio: 0.6, min_age: '90D' }),
  rank('Porter', { min_ratio: 0.6, min_age: '30D', min_uploads: 30 }, 'Uploader'),
  rank('Elder', { min_ratio: 0.8, min_age: '180D', min_uploads: 1 }),
  rank('Courier', { min_ratio: 0.8, min_age: '180D', min_uploads: 60 }, 'Uploader'),
  rank('Sage', { min_ratio: 1, min_age: '240D', min_uploads: 5, any_of: [{ min_uploaded: '10 TiB' }, { min_seed_size: '10 TiB' }] }),
  rank('Titan', { min_ratio: 1.5, min_age: '365D', min_uploads: 10, min_seed_size: '20 TiB' }),
  rank('Staff', { description: 'Runs the place' }, 'Staff allocated'),
];
const tracker = { id: 'alpha', name: 'Alpha', abbr: '', def_key: 'madeup', url: '', type: 'unit3d', enabled: true, targets: {}, target_group: '' } as unknown as Tracker;

const account = (days: number, fields: Record<string, unknown>, rates: Record<string, number> = {}) => ({
  ok: true, rates,
  fields: Object.fromEntries(Object.entries({
    group: 'Keeper', ratio: '2.00', uploaded: '30.00 TiB', seed_size: '12.00 TiB', uploads_approved: '0',
    join_date: new Date(Date.now() - days * 86400_000).toISOString(), ...fields,
  }).map(([k, value]) => [k, { value }])),
}) as unknown as TrackerStatsResponse;
const tips = (stats: TrackerStatsResponse, held = 'Keeper') =>
  coachTips(ranksAhead(ladder, held).map(g => rankOutlook(g, tracker, stats))).map(t => t.replace(/<\/?b>/g, '*'));

test('the ranks ahead are those after the one held, on its own ladder', () => {
  const names = (held: string) => ranksAhead(ladder, held).map(g => g.name);
  assert.deepEqual(names('Keeper'), ['Elder', 'Sage', 'Titan']);
  assert.deepEqual(names('keeper '), ['Elder', 'Sage', 'Titan']);
  assert.deepEqual(names('Porter'), ['Courier']);
  assert.deepEqual(names('Titan'), []);
  assert.deepEqual(names('Courier'), ['Member', 'Keeper', 'Elder', 'Sage', 'Titan'], 'the top of a side ladder: measure on the main one');
  assert.deepEqual(names('Staff'), ['Member', 'Keeper', 'Elder', 'Sage', 'Titan'], 'a rank staff give says nothing about the main ladder');
  assert.deepEqual(names('Nobody'), ['Member', 'Keeper', 'Elder', 'Sage', 'Titan'], 'a rank the def lacks');
});

test('the next rank, and the one to prepare for', () => {
  assert.deepEqual(tips(account(205, {})), [
    '*Elder* still needs Total Uploads (0 of 1).',
    'Looking further ahead: *Sage* is at least 1M 1W away. Until then, work on Total Uploads (0 of 5).',
  ]);
});

test('what will be done in time is not called work', () => {
  // 160 days to go: 8 TiB takes 100 at this pace, 5 uploads would take 500.
  const stats = account(205, { group: 'Sage', uploads_approved: '5' }, { seed_size: 81.92, uploads_approved: 0.01 });
  assert.deepEqual(tips(stats, 'Sage'), ['*Titan* is at least 5M 1W away. Until then, work on Total Uploads (5 of 10).']);
  const titan = rankOutlook(ladder[7], tracker, stats);
  assert.equal(titan.wait, 160);
  assert.equal(titan.days, undefined, 'at this pace the uploads come too late');

  const ready = account(205, { group: 'Sage', uploads_approved: '12' }, { seed_size: 81.92 });
  assert.deepEqual(tips(ready, 'Sage'), ["*Titan* is 5M 1W away, and you're on course for the rest."]);
  assert.equal(rankOutlook(ladder[7], tracker, ready).days, 160);
});

test('waiting is enough, and where it leads', () => {
  const stats = account(205, { uploads_approved: '12', seed_size: '25.00 TiB' });
  assert.deepEqual(tips(stats), [
    'You meet everything listed for *Elder*.',
    '*Sage* is 1M 1W away, and only needs time.',
    'Looking further ahead: *Titan* is 5M 1W away, and only needs time.',
  ]);
  const growing = account(400, { uploads_approved: '12' }, { seed_size: 20 });
  assert.deepEqual(tips(growing), [
    'You meet everything listed for *Sage*.',
    '*Titan* still needs Seed Size (12.00 TiB of 20 TiB).',
    'Carry on as you are and you should reach *Titan* in about 1Y 1M.',
  ]);
  assert.equal(tips(account(400, { uploads_approved: '12' }, { seed_size: 1 })).length, 2, 'two decades is no forecast');
});

test('one of several ways, and what Yata cannot see', () => {
  const stats = account(400, { uploads_approved: '12', uploaded: '4.00 TiB', seed_size: '3.00 TiB', ratio: '0.90' });
  assert.equal(tips(stats)[1],
    '*Sage* still needs Ratio (0.90 of 1.00) and either Uploaded (4.00 TiB of 10 TiB) or Seed Size (3.00 TiB of 10 TiB).');
  const blind = account(400, { uploads_approved: undefined });
  assert.equal(tips(blind)[0], "*Elder* still needs Total Uploads (1, which Yata can't see here).");
  assert.equal(rankOutlook(ladder[4], tracker, blind).days, undefined);
});

test('an estimated seed time is shown as one, and reaches nothing', () => {
  const longHaul = rank('Long Haul', { min_seedtime: '30D' });
  const outlook = (days: number, source: string) => {
    const stats = account(400, { avg_seed_time: days * 86400 });
    stats.fields.avg_seed_time.source = source as 'qui';
    return rankOutlook(longHaul, tracker, stats);
  };
  assert.equal(outlook(40, 'api').met, true);
  const guess = outlook(40, 'qui');
  assert.equal(guess.met, false);
  assert.equal(coachTips([guess])[0],
    "<b>Long Haul</b> still needs Avg Seed Time (1M, which qui's estimate says you have: check the tracker).");
  assert.match(renderTargetRow(guess.rows[0]), /title="Estimated from qui[^>]*>≈ 1M 1W 3D/);
  assert.doesNotMatch(renderTargetRow(outlook(40, 'api').rows[0]), /≈|Estimated/);
  assert.equal(outlook(20, 'qui').days, 10, 'short of it, it is still a time to wait');
  assert.equal(coachTips([outlook(20, 'api')])[0], '<b>Long Haul</b> is about 10D away if you keep seeding.');
  assert.equal(coachTips([outlook(20, 'qui')])[0], '<b>Long Haul</b> is about 10D away if you keep seeding.'
    + " That's by qui's estimate of your seed time, which reads high: check the tracker.");
});

test('the top of the ladder', () => {
  assert.deepEqual(tips(account(400, {}), 'Titan'), ['There is no higher rank here to work toward.']);
  assert.deepEqual(tips(account(400, { uploads_approved: '12', seed_size: '25 TiB' })), ['You meet everything listed for *Titan*.']);
});

// ── On the page ─────────────────────────────────────────────────────────────

const doc = page.document;
const $$ = (sel: string) => [...doc.querySelectorAll<HTMLElement>(sel)];
const text = (e: Element) => e.textContent!.replace(/\s+/g, ' ').trim();
async function open(stats: TrackerStatsResponse | undefined, groups = ladder): Promise<void> {
  state.setTrackers([tracker]);
  state.setGroupDefs({ madeup: groups });
  for (const id of Object.keys(state.statsCache)) delete state.statsCache[id];
  if (stats) state.statsCache['alpha'] = stats;
  detail.openTrackerDetail('alpha');
  await until(() => $$('.detail-chart').length > 0 && $$('.detail-chart').every(e => !/Loading/.test(e.textContent!)), 'the page');
}
const toggle = (sel: string, on: boolean) => {
  const el = doc.querySelector<HTMLDetailsElement>(sel)!;
  el.open = on;
  el.dispatchEvent(new Event('toggle'));
};

test('it stays closed until opened, and open once it is', async () => {
  await open(account(205, {}));
  assert.equal($$('.coach').length, 1);
  assert.equal($$('.coach[open]').length, 0);
  toggle('.coach', true);
  toggle('.coach-every', true);
  detail.redrawDetail();
  assert.equal($$('.coach[open]').length, 1);
  assert.equal($$('.coach-every[open]').length, 1);
  toggle('.coach', false);
  detail.redrawDetail();
  assert.equal($$('.coach[open]').length, 0);
  assert.equal(localStorage.getItem('yata.detail.coach'), '0');
});

test('it draws the ranks ahead, and every rank by ladder', async () => {
  await open(account(205, {}), [rank('Parked', { description: 'On leave' }, 'Staff allocated'), ...ladder]);
  assert.deepEqual($$('.coach-ranks .coach-rank-head').map(text), ['Elder', 'Sage1M 1W+', 'Titan5M 1W+']);
  const sage = $$('.coach-ranks .coach-rank')[1];
  assert.match(text(sage.querySelector('.target-goal-line')!), /^5 more by (?!.*\d{4})/);
  assert.match(text(sage.querySelector('.coach-done')!), /Ratio/);
  assert.equal(sage.querySelectorAll('.anyof-wrap').length, 0, 'one of the two is met already');

  assert.deepEqual($$('.coach-list > *').map(e => text(e.querySelector('summary') ?? e)), [
    'Leech', 'Member', 'Keeperyour rank', 'Elder', 'Sage1M 1W+', 'Titan5M 1W+',
    'Uploader', 'Porter', 'Courier',
    'Staff allocated', 'Parked', 'Staff',
  ], 'the main ladder, then those to work up, then the ranks that are given');
  assert.match(text($$('.coach-list .coach-rank').find(e => /Staff/.test(e.textContent!))!), /Runs the place/);
});

test('a date far off names its year', () => {
  const in_ = (days: number) => fmtDueDate(new Date(Date.now() + days * 86400_000).toISOString().slice(0, 10));
  assert.doesNotMatch(in_(200), /\d{4}/);
  assert.match(in_(500), /\d{4}/);
});

test("a rank's name and note are text, not markup", async () => {
  await open(account(205, {}), [rank('Keeper'), rank('<img src=x>', { min_uploads: 3, note: '<b>note</b>' })]);
  assert.equal($$('.coach img, .coach .target-group-desc b').length, 0);
  assert.match(text($$('.coach-tips')[0]), /<img src=x> still needs Total Uploads \(0 of 3\)/);
});

test('no ladder or no stats, no coach', async () => {
  await open(account(205, {}), [rank('Keeper'), rank('Staff', { description: 'Runs the place' })]);
  assert.equal($$('.coach').length, 0);
  await open(undefined);
  assert.equal($$('.coach').length, 0);
});
