// Run with `npm test` in web/.
// The tracker panel's session cookie field: the optional scraping extra, or
// the credential itself for an API that signs in with it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { openPage } from './page.ts';

const page = openPage();
const state = await import('../src/state.ts');
const panel = await import('../src/components/trackerPanel.ts');

const later = async () => {};
const nothing = () => {};
const deps = {
  loadTrackers: later, refreshSingle: later, loadScrapeStatus: later, loadTestStatus: later, toast: nothing,
  scrapeProfile: later, loadSettings: later, renderTable: nothing, renderGrid: nothing, renderAggCards: nothing,
};
const text = (id: string) => page.document.getElementById(id)?.textContent ?? '';

test('the cookie is required for an API that signs in with it, and optional otherwise', () => {
  state.setTrackers([
    { id: 'c1', name: 'Lantern', url: 'https://lantern.example.com', type: 'custom', def_key: '', enabled: true, required_fields: ['session_cookie'] },
    { id: 'k1', name: 'Beacon', url: 'https://beacon.example.com', type: 'unit3d', def_key: '', enabled: true, required_fields: [] },
  ] as any);

  panel.openEditModal('c1', state.trackers, state.statsCache, state.appSettings, deps);
  assert.match(text('modal-session-cookie-label'), /\*/);
  assert.doesNotMatch(text('modal-session-cookie-label'), /optional/);
  assert.match(text('modal-session-cookie-hint'), /API signs in with it/);

  panel.openEditModal('k1', state.trackers, state.statsCache, state.appSettings, deps);
  assert.match(text('modal-session-cookie-label'), /optional/);
  assert.doesNotMatch(text('modal-session-cookie-hint'), /signs in/);
});
