// Run with `npm test` in web/.
// Which addresses an entry in defs/optout.json covers: the host and what is
// under it, as the server matches (OptOut in internal/defs/registry.go).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findOptOut, importOptOutMessage } from '../src/utils/optout.ts';

test('an opt-out covers its host and its subdomains, and nothing that only ends alike', () => {
  const list = [{ name: 'None', host: '' }, { name: 'Alice', host: 'www.example.com' }];
  for (const url of ['https://example.com', 'example.com/login', 'https://www.example.com:8443/', 'https://forum.example.com']) {
    assert.equal(findOptOut(list, url)?.name, 'Alice', url);
  }
  for (const url of ['https://notexample.com', 'https://example.com.invalid', '']) {
    assert.equal(findOptOut(list, url), undefined, url);
  }
});

test('a refused import says which tracker it would have moved, and why it can\'t', () => {
  assert.equal(importOptOutMessage({ name: 'Alice', host: 'example.com', note: 'Asked in May.' }),
    'Import failed: it gives Alice another address. Alice has asked not to be supported by Yata. Asked in May.');
});
