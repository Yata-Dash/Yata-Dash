// Run with `npm test` in web/.
// The tracker panel's typed-in stats (a manual tracker's numbers).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const page = openPage(r => (r.method === 'PUT' ? { body: { id: 't1', ...r.body } } : undefined));
const state = await import('../src/state.ts');
const panel = await import('../src/components/trackerPanel.ts');

const later = async () => {};
const nothing = () => {};
const deps = {
  loadTrackers: later, refreshSingle: later, loadScrapeStatus: later, loadTestStatus: later, toast: nothing,
  scrapeProfile: later, loadSettings: later, renderTable: nothing, renderGrid: nothing, renderAggCards: nothing,
};

test('a removed stat is not sent', async () => {
  state.setTrackers([{
    id: 't1', name: 'Alpha', url: 'https://alpha.example.com', type: 'manual', def_key: '', enabled: true,
    manual_stats: { uploaded: '1.00 GiB', downloaded: '512.00 MiB' },
  } as any]);
  panel.openEditModal('t1', state.trackers, state.statsCache, state.appSettings, deps);
  const trash = page.document.querySelector('#modal-manual-rows [data-manual-key="uploaded"] [data-click="modalRemoveManualRow"]');
  assert.ok(trash, 'the remove button');
  trash!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
  assert.equal(page.document.querySelector('#modal-manual-rows [data-manual-key="uploaded"]'), null);
  await panel.saveTracker(deps);
  const sent = page.sent.filter(r => r.method === 'PUT').at(-1);
  assert.deepEqual(Object.keys(sent!.body.manual_stats), ['downloaded']);
});
