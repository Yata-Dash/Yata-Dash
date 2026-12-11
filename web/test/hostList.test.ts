// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseHosts } from '../src/utils/hostList.ts';

test('a pasted run of names is split and lower-cased', () => {
  assert.deepEqual(parseHosts(' Yata.Example.com, box.example.org  lan.example.net '),
    ['yata.example.com', 'box.example.org', 'lan.example.net']);
  assert.deepEqual(parseHosts(' , '), []);
});
