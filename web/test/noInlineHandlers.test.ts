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

test('the page loads script only from files', () => {
  const page = sources.find(s => s.file.endsWith('templates/index.html'));
  assert.ok(page, 'the scan reads templates/index.html');
  const inline = [...page.text.matchAll(/<script\b([^>]*)>/gi)].filter(m => !/\bsrc=/.test(m[1]));
  assert.deepEqual(inline.map(m => m[0]), []);
});

test('no source calls a function through window', () => {
  // main.ts puts nothing on window any more, so a call like this throws.
  const found = sources.flatMap(({ file, text }) =>
    [...text.matchAll(/\(window as [^;\n]*?\)\s*\.\s*\w+\s*(?:\?\.)?\(/g)].map(m => `${file}:${text.slice(0, m.index).split('\n').length} ${m[0]}`));
  assert.deepEqual(found, []);
});
