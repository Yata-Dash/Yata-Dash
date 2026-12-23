// Run with `npm test` in web/.
// The search over the tracker picker in the Add Tracker form.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const def = (key: string, name: string, more = {}) =>
  ({ key, name, abbr: key.toUpperCase(), type: 'unit3d', url: `https://${key}.invalid`, approval_status: 'approved', ...more });
const defs = {
  types: [{ key: 'unit3d', label: 'UNIT3D' }], issues: [],
  trackers: [def('al', 'Alder'), def('ash', 'Ash'), def('bir', 'Birch'), def('old', 'Oldwood', { retired: true })],
};
let answerTest = () => {};
const { sent } = openPage(r => {
  if (r.path === '/api/defs') return { body: defs };
  if (r.path === '/api/trackers/test-adhoc') return new Promise(done => { answerTest = () => done({ body: { ok: true } }); });
  return undefined;
});
const panel = await import('../src/components/trackerPanel.ts');

const $ = <T extends HTMLElement = HTMLInputElement>(id: string) => document.getElementById(id) as T;
const picker = () => $<HTMLSelectElement>('modal-add-select');
const search = (q: string) => { $('modal-add-search').value = q; panel.onAddTrackerFilter(); };
const formShown = () => $('modal-credentials-section').style.display !== 'none';
/** What is chosen, on the picker and in the form under it. */
const chosen = () => [picker().value, formShown() ? $('modal-name').value : '', $('modal-save-btn').textContent];
const NOTHING = ['', '', 'Add Tracker'];

test('a search with one match chooses it, and opens its form', async () => {
  await panel.openAddModal({} as never);
  assert.deepEqual(chosen(), NOTHING);
  search('a');
  assert.deepEqual(chosen(), NOTHING, 'two match');
  assert.match(picker().options[0].textContent!, /2 matches/);
  search('ald');
  assert.deepEqual(chosen(), ['al', 'Alder', 'Add Alder']);
  search('bir');
  assert.deepEqual(chosen(), ['bir', 'Birch', 'Add Birch'], 'by its abbreviation, in place of the other');
});

test('typing on keeps what was chosen and typed, while it is listed', () => {
  search('ash');
  $('modal-name').value = 'My Ash';
  for (const q of ['ash ', 'a', '']) {
    search(q);
    assert.deepEqual(chosen(), ['ash', 'My Ash', 'Add Ash'], `"${q}"`);
  }
});

test("one tracker's key, cookie and test never reach the next", async () => {
  search('ald');
  for (const id of ['modal-key', 'modal-session-cookie', 'modal-username']) $(id).value = 'made-up';
  const testing = panel.modalTestTracker();
  search('birch');
  for (const id of ['modal-key', 'modal-session-cookie', 'modal-username']) assert.equal($(id).value, '', id);
  answerTest();
  await testing;
  assert.equal($('modal-test-result').style.display, 'none');
  assert.equal($<HTMLButtonElement>('modal-test-btn').disabled, false);
});

test('with nothing chosen any more, nothing can be added', async () => {
  search('ald');
  search('zzz');
  const said: string[] = [];
  await panel.saveTracker({ toast: (msg: string) => said.push(msg) } as never);
  assert.deepEqual(said, ['Name is required']);
  assert.ok(!sent.some(r => r.path === '/api/trackers' && r.method === 'POST'));
});

test('no match, a tracker that shut down included, chooses nothing', () => {
  search('ash');
  search('oldwood');
  assert.deepEqual(chosen(), NOTHING);
  assert.match(picker().options[0].textContent!, /0 matches/);
});

test('adding by hand goes on while searching, until one tracker matches', () => {
  search('');
  picker().value = '__manual__';
  panel.onAddTrackerSelect();
  search('a');
  assert.equal(picker().value, '__manual__');
  assert.notEqual($('modal-add-type-group').style.display, 'none');
  search('birch');
  assert.deepEqual(chosen(), ['bir', 'Birch', 'Add Birch']);
  assert.equal($('modal-add-type-group').style.display, 'none');
});
