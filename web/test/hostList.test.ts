// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { hasHosts, parseHosts } from '../src/utils/hostList.ts';

test('a pasted run of names is split and lower-cased', () => {
  assert.deepEqual(parseHosts(' Yata.Example.com, box.example.org  lan.example.net '),
    ['yata.example.com', 'box.example.org', 'lan.example.net']);
  assert.deepEqual(parseHosts(' , '), []);
});

test('names are on the list only when all of them are, compared without case', () => {
  const list = ['A.example.com', 'b.example.com'];
  assert.ok(hasHosts(list, ['a.example.com']));
  assert.ok(hasHosts(list, ['B.example.com', 'a.example.com']));
  assert.ok(!hasHosts(list, ['a.example.com', 'c.example.com']));
  assert.ok(!hasHosts([], ['a.example.com']));
});
