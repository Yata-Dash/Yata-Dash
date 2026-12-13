// Inline event handlers (onclick="…") are moving to data attributes handled by
// utils/actions.ts, so the page can forbid inline script. The files listed
// here have none left; the list grows until it is every file.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const DONE = [
  'src/views/grid.ts', 'src/views/table.ts',
  'src/components/trackersTab.ts', 'src/components/tokensTab.ts', 'src/components/trackerPanel.ts',
  'src/components/accountSettings.ts', 'src/components/settingsPage.ts', 'src/components/qui.ts',
  'src/components/logs.ts', 'src/components/cols.ts', 'src/components/capabilities.ts',
  'src/views/detail.ts', 'src/views/pathways.ts', 'src/components/profile.ts',
];

for (const file of DONE) {
  test(`${file} has no inline event handlers`, () => {
    const text = readFileSync(new URL(`../${file}`, import.meta.url), 'utf8');
    assert.deepEqual(text.match(/\bon[a-z]+="[^"]*"/g) ?? [], []);
  });
}
