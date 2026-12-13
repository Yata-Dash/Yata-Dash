// Run with `npm test` in web/.
// Detail's "What this tracker reports" card remembers whether it was left open.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const page = openPage();
const { capabilityCard } = await import('../src/components/capabilities.ts');
const caps = { known: true, ladder_total: 3, met_api: 2, met_scrape: 2, scrape_possible: false, fields: [] } as any;

test('opening the card is remembered for the next one drawn', () => {
  page.document.body.insertAdjacentHTML('beforeend', `<div id="caps">${capabilityCard(caps)}</div>`);
  const card = page.document.querySelector<HTMLDetailsElement>('#caps details')!;
  assert.equal(card.open, false);
  card.open = true;
  card.dispatchEvent(new Event('toggle'));
  page.document.getElementById('caps')!.innerHTML = capabilityCard(caps);
  assert.equal(page.document.querySelector<HTMLDetailsElement>('#caps details')!.open, true);
});
