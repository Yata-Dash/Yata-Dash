// Run with `npm test` in web/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { addHosts, parseHosts, removeHost } from '../src/utils/hostList.ts';

test('a pasted run of names is split and lower-cased', () => {
  assert.deepEqual(parseHosts(' Yata.Example.com, box.example.org  lan.example.net '),
    ['yata.example.com', 'box.example.org', 'lan.example.net']);
  assert.deepEqual(parseHosts(' , '), []);
});

test('only names not already on the list are added, compared without case', () => {
  assert.deepEqual(addHosts(['A.example.com'], ['a.example.com', 'b.example.com']),
    ['A.example.com', 'b.example.com']);
  assert.equal(addHosts(['a.example.com'], ['a.example.com']), null);
});

test('a name removed by a save queued earlier can be added again', () => {
  // The list the add sees is the one the queued removal left, not the one
  // the page showed when the name was typed.
  const shown = ['a.example.com'];
  const afterQueuedRemoval = removeHost(shown, 'a.example.com');
  assert.deepEqual(afterQueuedRemoval, []);
  assert.deepEqual(addHosts(afterQueuedRemoval ?? shown, ['a.example.com']), ['a.example.com']);
});

test('removing a name that is already gone changes nothing', () => {
  assert.equal(removeHost(['a.example.com'], 'b.example.com'), null);
});

test('a name is removed whatever its case, as it is compared when added', () => {
  assert.deepEqual(removeHost(['A.example.com', 'b.example.com'], 'a.example.com'), ['b.example.com']);
});
