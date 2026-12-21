// Run with `npm test` in web/.
// How an invite route shows the rank it asks for: met by its targets, met by
// the rank held, or reached but still to be bought.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { PathwayClassEval, PathwayPath, PathwayReqProgress, PathwayStep } from '../src/types';
import { openPage } from './page.ts';

const page = openPage();
const { classSection, pathEtaLabel, pathEtaTitle } = await import('../src/views/pathways.ts');
const { routeEtaChip } = await import('../src/views/detail.ts');
const { PACE_TITLE } = await import('../src/utils/pace.ts');

const show = (ce: Partial<PathwayClassEval>) => {
  const el = page.document.createElement('div');
  el.innerHTML = classSection({ name: 'Silver', met: false, eta_days: 0, reqs: [], ...ce }, false);
  return el.textContent!.replace(/\s+/g, ' ').trim();
};

test('a rank says how it is met, or that it has to be bought', () => {
  assert.equal(show({ met: true }), 'Silver ✓ met');
  assert.equal(show({ met: true, held: true }), 'Silver ✓ held');
  assert.equal(show({ buy: true, has_unknown: true }), 'Silver ready to buy');
  assert.equal(show({ has_unknown: true }), 'Silver');
});

test('a path whose last requirement is buying a rank says so', () => {
  const silver = (ce: Partial<PathwayClassEval>): PathwayReqProgress =>
    ({ label: 'Silver', met: false, eta_days: 0, has_unknown: true, classes: [{ name: 'Silver', met: false, eta_days: 0, reqs: [], ...ce }] });
  const ratio = (met: boolean): PathwayReqProgress => ({ label: 'Ratio', met, eta_days: met ? 0 : -1, kind: 'ratio', have: 1, need: met ? 1 : 2 });
  const label = (...reqs: PathwayReqProgress[]) =>
    pathEtaLabel({ total_eta_days: 0, has_unknown: true, pace_days: 0, pace_unknown: true, steps: [{ reqs }] } as unknown as PathwayPath);

  assert.equal(label(silver({ buy: true })), 'Only a rank to buy');
  assert.equal(label(silver({ buy: true }), ratio(true)), 'Only a rank to buy');
  assert.equal(label(silver({ buy: true }), ratio(false)), 'Only stats left');
  assert.equal(label(silver({})), 'Only stats left');
});

// A path's time: exact where account age sets it, "at your pace" where stats
// do, and never "0D" or a number made up for stats with no rate.
test('a path says how long it takes, and what sets the time', () => {
  const uploads: PathwayReqProgress = { label: 'Uploads: 1', met: false, eta_days: -1, kind: 'uploads', have: 0, need: 1 };
  const path = (age: number, pace: number, paceUnknown: boolean, extra: Partial<PathwayPath> = {}) =>
    ({ total_eta_days: age, has_unknown: true, pace_days: pace, pace_unknown: paceUnknown, steps: [{ reqs: [uploads] }], ...extra }) as unknown as PathwayPath;
  const both = (p: PathwayPath) => [pathEtaLabel(p), pathEtaTitle(p)];

  // Only an upload count left, none made: no number at all.
  assert.deepEqual(both(path(0, 0, true)), ['Only stats left', '']);
  // Upload and seed size left, age met: the slowest stat at its pace.
  assert.deepEqual(both(path(0, 75, false)), ['Only stats left · ≈ 2M 2W at your pace', PACE_TITLE]);
  // The same, with an upload count still to make as well.
  assert.equal(pathEtaLabel(path(0, 75, true)), 'Only stats left · ≈ 2M 2W+ at your pace');
  // Stats outlast the account-age wait.
  assert.equal(pathEtaLabel(path(30, 75, false)), '≈ 2M 2W at your pace');
  // Less than half a day of stats left: never "0D".
  assert.deepEqual(both(path(0, 0.25, false)), ['Only stats left · under a day at your pace', PACE_TITLE]);
  assert.equal(pathEtaLabel(path(0, 0.25, true)), 'Only stats left');
  // Account age is the longest wait: exact, no pace wording.
  assert.deepEqual(both(path(90, 90, false)), ['3M', '']);
  assert.equal(pathEtaLabel(path(90, 90, true)), '3M+');
  // Less than half a day of account age left: in words, not "0D", and exact.
  assert.deepEqual(both(path(0.25, 0.25, false)), ['under a day', '']);
  assert.equal(pathEtaLabel(path(0.25, 0.25, true)), 'Only stats left');
  assert.equal(pathEtaLabel(path(0.25, -1, true)), 'Only stats left');
  // Past the two-year horizon, or no join date: the age floor, or stats left.
  assert.equal(pathEtaLabel(path(90, -1, true)), '3M+');
  assert.equal(pathEtaLabel(path(0, -1, true)), 'Only stats left');
  // Nothing left; a disabled tracker.
  assert.equal(pathEtaLabel(path(0, 0, false, { has_unknown: false })), 'Ready now');
  assert.deepEqual(both(path(0, 75, false, { start_disabled: true })), ['Timeline unknown', '']);
});

test('a route on the Detail page is short, and silent without a number', () => {
  const chip = (eta: number, pace: number, paceUnknown = false) => {
    const el = page.document.createElement('div');
    el.innerHTML = routeEtaChip({ eta_days: eta, has_unknown: true, pace_days: pace, pace_unknown: paceUnknown } as PathwayStep);
    return [el.textContent, el.querySelector('span')?.getAttribute('title') ?? ''];
  };
  assert.deepEqual(chip(0, 0, true), ['', ''], 'only stats with no rate left');
  assert.deepEqual(chip(0, 75), ['≈ 2M 2W', PACE_TITLE]);
  assert.deepEqual(chip(0, 0.25), ['under a day', PACE_TITLE]);
  assert.deepEqual(chip(0.25, 0.25), ['under a day', '']);
  assert.deepEqual(chip(90, 90, true), ['3M+', '']);
});

// The expanded requirements and a rank's own row: never "0D" either.
test('a requirement or rank due in under a day says so', () => {
  const req = (kind: string, eta: number, unknown = false): PathwayReqProgress =>
    ({ label: kind, met: false, eta_days: eta, has_unknown: unknown, kind, have: 29, need: 30, have_text: '29', need_text: '30' });
  const chips = (ce: Partial<PathwayClassEval>) => {
    const el = page.document.createElement('div');
    el.innerHTML = classSection({ name: 'Silver', met: false, eta_days: 0, reqs: [], ...ce }, false);
    return [...el.querySelectorAll('.pw-req-eta')].map(e => e.textContent);
  };

  // Account age is exact, a stat projected; under a day needs no "≈".
  assert.deepEqual(chips({ eta_days: 0.25, reqs: [req('age', 0.25), req('uploaded', 0.25)] }),
    ['under a day', 'in under a day', 'under a day']);
  // Beside something unprojectable, under a day gives no number.
  assert.deepEqual(chips({ eta_days: 0.25, has_unknown: true, reqs: [req('uploaded', 0.25, true)] }), []);
  // A day or more reads as before.
  assert.deepEqual(chips({ eta_days: 3, has_unknown: true, reqs: [req('age', 3), req('uploaded', 3, true)] }),
    ['≈ 3D+', 'in 3D', '≈ 3D+']);
});
