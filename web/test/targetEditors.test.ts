// Run with `npm test` in web/.
// Targets are edited in two places: the card's popover and the tracker panel.
// They look different, but must read, check and send the same thing.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const page = openPage(r => (r.method === 'PUT' ? { body: { id: 't1', ...r.body } } : undefined));
const state = await import('../src/state.ts');
const panel = await import('../src/components/trackerPanel.ts');
const popover = await import('../src/components/targetsPopover.ts');
const { defaultGoalDeadline } = await import('../src/utils/pacing.ts');

const nothing = () => {};
const later = async () => {};
const toasts: string[] = [];
const toast = (msg: string) => { toasts.push(msg); };
const editDeps = {
  loadTrackers: later, refreshSingle: later, loadScrapeStatus: later, loadTestStatus: later, toast,
  scrapeProfile: later, loadSettings: later, renderTable: nothing, renderGrid: nothing, renderAggCards: nothing,
};
popover.initTargetsPopover({
  trackers: () => state.trackers, groupDefs: () => state.groupDefs, loadTrackers: later, toast,
});

/** A manual tracker with a join date typed in, and no stats yet. */
function tracker(): any {
  return {
    id: 't1', name: 'Alpha', url: 'https://alpha.example.com', def_key: '', enabled: true,
    join_date: '2026-10-01', target_group: '',
    targets: { ratio: '1.5', days: '365' }, target_deadlines: { ratio: '2027-03-01' },
  };
}
const $ = <T extends Element = HTMLElement>(sel: string) => page.document.querySelector(sel) as T | null;
const puts = () => page.sent.filter(r => r.method === 'PUT').map(r => r.body);

beforeEach(() => {
  state.setTrackers([tracker()]);
  page.sent.length = 0;
  toasts.length = 0;
});

// Each editor, opened on the tracker, as the steps a user takes.
const editors = {
  popover: {
    rows: '#targets-popover-rows',
    picker: '#targets-popover-add-select',
    open() { popover.openTargetsPopover('t1', page.document.body as HTMLElement); },
    add() { ($('#targets-popover-add-btn') as HTMLButtonElement).click(); },
    remove: (key: string) => $(`#targets-popover-rows [data-remove="${key}"]`),
    async save() { ($('#targets-popover-apply') as HTMLButtonElement).click(); await new Promise(r => setTimeout(r, 20)); },
  },
  panel: {
    rows: '#modal-target-rows',
    picker: '#modal-target-add-select',
    open() { panel.openEditModal('t1', state.trackers, state.statsCache, state.appSettings, editDeps); },
    add() { panel.modalAddTargetRow(); },
    remove: (key: string) => $(`#modal-target-rows [data-target-key="${key}"] .chip-item-view [data-click="modalRemoveTargetRow"]`),
    async save() { await panel.saveTracker(editDeps); },
  },
};

for (const [name, ed] of Object.entries(editors)) {
  const row = (key: string) => $(`${ed.rows} [data-target-key="${key}"]`);
  const input = (key: string) => row(key)?.querySelector<HTMLInputElement>('[data-target-input]') ?? null;
  const date = (key: string) => row(key)?.querySelector<HTMLInputElement>('[data-target-deadline]') ?? null;
  const offered = () => [...$<HTMLSelectElement>(ed.picker)!.options].map(o => o.value).filter(Boolean);
  const addStat = (key: string) => { $<HTMLSelectElement>(ed.picker)!.value = key; ed.add(); };

  test(`${name}: shows the stored targets, and offers only the stats not yet added`, () => {
    ed.open();
    assert.equal(input('ratio')?.value, '1.5');
    assert.equal(date('ratio')?.value, '2027-03-01');
    assert.ok(row('days'), 'account age row');
    assert.equal(date('days'), null, 'account age has no goal date');
    assert.ok(!offered().includes('ratio') && !offered().includes('days'));
    assert.ok(offered().includes('bonus_points'));
    assert.equal($<HTMLSelectElement>(ed.picker)!.options[0].textContent, '— choose a stat —');
  });

  test(`${name}: an added stat leaves the picker, and is sent with its goal date`, async () => {
    ed.open();
    addStat('bonus_points');
    assert.ok(!offered().includes('bonus_points'));
    input('bonus_points')!.value = '25000';
    date('bonus_points')!.value = '2027-06-01';
    await ed.save();
    const sent = puts().at(-1);
    assert.equal(sent.targets.bonus_points, '25000');
    assert.equal(sent.targets.ratio, '1.5');
    assert.deepEqual(sent.target_deadlines, { ratio: '2027-03-01', bonus_points: '2027-06-01' });
  });

  test(`${name}: a removed target is offered again, and not sent`, async () => {
    ed.open();
    const btn = ed.remove('ratio');
    assert.ok(btn, 'the remove button');
    btn!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    assert.equal(row('ratio'), null);
    assert.ok(offered().includes('ratio'));
    await ed.save();
    assert.deepEqual(puts().at(-1).targets, { days: '365' });
  });

  test(`${name}: an empty goal date is filled from the account age target when first opened`, () => {
    ed.open();
    addStat('uploaded');
    const el = date('uploaded')!;
    el.dispatchEvent(new Event('focusin', { bubbles: true }));
    assert.equal(el.value, defaultGoalDeadline('1Y', '2026-10-01'));
  });

  test(`${name}: a value that can't be read is flagged when left, and nothing is sent`, async () => {
    ed.open();
    addStat('uploaded');
    const el = input('uploaded')!;
    el.value = 'lots';
    el.dispatchEvent(new Event('focusout', { bubbles: true }));
    assert.ok(el.classList.contains('input-error'));
    await ed.save();
    assert.equal(puts().length, 0);
  });

  test(`${name}: a readable value is rewritten in its usual form when left`, () => {
    ed.open();
    addStat('uploaded');
    const el = input('uploaded')!;
    el.value = '200g';
    el.dispatchEvent(new Event('focusout', { bubbles: true }));
    assert.ok(!el.classList.contains('input-error'));
    assert.notEqual(el.value, '200g');
  });
}
