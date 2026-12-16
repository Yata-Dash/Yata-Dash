// Run with `npm test` in web/.
// How an invite route shows the rank it asks for: met by its targets, met by
// the rank held, or reached but still to be bought.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { PathwayClassEval, PathwayPath, PathwayReqProgress } from '../src/types';
import { openPage } from './page.ts';

const page = openPage();
const { classSection, pathEtaLabel } = await import('../src/views/pathways.ts');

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
    pathEtaLabel({ total_eta_days: 0, has_unknown: true, steps: [{ reqs }] } as unknown as PathwayPath);

  assert.equal(label(silver({ buy: true })), '0D+ - Only a rank to buy');
  assert.equal(label(silver({ buy: true }), ratio(true)), '0D+ - Only a rank to buy');
  assert.equal(label(silver({ buy: true }), ratio(false)), '0D+ - Only stats left');
  assert.equal(label(silver({})), '0D+ - Only stats left');
});
