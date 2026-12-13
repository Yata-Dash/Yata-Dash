// Run with `npm test` in web/.
// No markup carries an inline event handler (onclick="…"): elements name an
// action from utils/actions.ts instead, which is what lets the page's
// Content-Security-Policy forbid inline script. An inline handler would be
// refused by the browser, so this catches one before it ships.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sources } from './markup.ts';

test('no template or source file has an inline event handler', () => {
  const found = sources.flatMap(({ file, text }) =>
    [...text.matchAll(/\bon[a-z]+=["']/gi)].map(m => `${file}:${text.slice(0, m.index).split('\n').length} ${m[0]}`));
  assert.deepEqual(found, []);
});
